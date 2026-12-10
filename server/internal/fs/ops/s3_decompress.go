// S3-aware decompress operation: extracts a single archive (zip, tar, tar.gz)
// that lives on a local root or an S3 root into a destination folder on the
// matching storage type. S3 archives are downloaded into a temporary
// workspace under tmp_dir, extracted there with the shared extractors, and
// the result is uploaded back to S3 (or left in place for local
// destinations). The workspace is always cleaned up.
package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// S3DecompressPlan is a validated, resolved archive and the folder to extract
// it into. Archive and ExtractDir are resolved paths (local) or /s3/...
// virtual paths; the kinds say which.
type S3DecompressPlan struct {
	Archive     string `json:"archive"`
	ArchiveKind string `json:"archiveKind"`
	Format      string `json:"format"`
	ExtractDir  string `json:"extractDir"`
	ExtractKind string `json:"extractKind"`
}

// S3DecompressResolve validates the request, resolves the single archive
// against the local and S3 roots, and derives the extraction destination:
// `into == ""` extracts into the archive's own folder, `into != ""` into a
// sibling folder named after that value (renumbered " (1)", … when taken).
func S3DecompressResolve(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, paths []string, into string) (*S3DecompressPlan, error) {
	paths = uniqueTrim(paths)
	if len(paths) == 0 {
		return nil, ErrEmptyPaths
	}
	if len(paths) > 1 {
		return nil, DecompressMultiplePaths
	}

	ep, err := resolveSourceEndpoint(ctx, localRoots, s3Roots, paths[0])
	if err != nil {
		return nil, err
	}
	isDir, err := endpointIsDir(ctx, ep)
	if err != nil {
		return nil, err
	}
	if isDir {
		return nil, fmt.Errorf("%w: %q", DecompressUnsupportedFormat, baseOfEndpoint(ep))
	}
	format := decompressFormat(baseOfEndpoint(ep))
	if format == "" {
		return nil, DecompressUnsupportedFormat
	}

	// Destination: the archive's parent folder, optionally under `into`.
	dir := parentEndpoint(ep)
	plan := &S3DecompressPlan{
		Archive:     ep.path,
		ArchiveKind: ep.kind,
		Format:      format,
		ExtractKind: ep.kind,
	}
	trimmed := strings.TrimSpace(into)
	if trimmed == "" {
		plan.ExtractDir = dir.path
		return plan, nil
	}
	if ep.kind == KindS3 {
		base := s3Join(dir.key, filepath.Clean(trimmed))
		free, err := s3KeyFree(ctx, dir.root, base)
		if err != nil {
			return nil, err
		}
		if !free {
			n := 1
			for {
				cand := s3Join(dir.key, filepath.Clean(trimmed)+" ("+fmt.Sprint(n)+")")
				free, err := s3KeyFree(ctx, dir.root, cand)
				if err != nil {
					return nil, err
				}
				if free {
					base = cand
					break
				}
				n++
			}
		}
		plan.ExtractDir = dir.root.VirtualPath(base)
		return plan, nil
	}
	root := uniqueDir(filepath.Join(dir.path, filepath.Clean(trimmed)))
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	plan.ExtractDir = root
	return plan, nil
}

// s3KeyFree reports whether a key is free (no object and no children).
func s3KeyFree(ctx context.Context, root *s3fs.Root, key string) (bool, error) {
	ok, err := root.Exists(ctx, key)
	if err != nil || ok {
		return false, err
	}
	has, err := root.HasChildren(ctx, key)
	return !has, err
}

// S3DecompressRun executes the plan: an S3 archive is downloaded into a
// temporary workspace under tmp_dir, the archive is extracted with the shared
// extractors, and for S3 destinations every extracted file is uploaded under
// the destination prefix (empty directories become zero-byte markers). The
// workspace is removed when the run ends.
func S3DecompressRun(ctx context.Context, plan *S3DecompressPlan, prog *task.Progression, cfg *S3CopyConfig, localRoots *fs.Roots, s3Roots *s3fs.Roots) error {
	if cfg == nil || strings.TrimSpace(cfg.TmpDir) == "" {
		return errors.New("s3 decompress requires a tmp_dir")
	}
	work, err := os.MkdirTemp(cfg.TmpDir, "filetoaster-s3decompress-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// Materialize the archive locally when it lives on S3.
	archivePath := plan.Archive
	if plan.ArchiveKind == KindS3 {
		root, key, err := s3Roots.Resolve(plan.Archive)
		if err != nil {
			return err
		}
		archivePath = filepath.Join(work, s3Base(key))
		f, err := os.Create(archivePath)
		if err != nil {
			return err
		}
		if err := root.Download(ctx, key, f, nil); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}

	extractDir := plan.ExtractDir
	if plan.ExtractKind == KindS3 {
		// Extract into the workspace, then upload the tree to S3.
		extractDir = filepath.Join(work, "extract")
		if err := os.MkdirAll(extractDir, 0o755); err != nil {
			return err
		}
	}

	dPlan := &DecompressPlan{Archive: archivePath, Format: plan.Format, ExtractDir: extractDir}
	if err := DecompressRun(ctx, dPlan, prog, &DecompressConfig{BufferSize: cfg.BufferSize}); err != nil {
		return err
	}
	if plan.ExtractKind == KindLocal {
		return nil
	}

	// Upload the extracted tree to the S3 destination.
	root, destKey, err := s3Roots.Resolve(plan.ExtractDir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(extractDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == extractDir {
			return nil
		}
		rel, rerr := filepath.Rel(extractDir, p)
		if rerr != nil {
			return rerr
		}
		key := s3Join(destKey, filepath.ToSlash(rel))
		if d.IsDir() {
			entries, rerr := os.ReadDir(p)
			if rerr != nil {
				return rerr
			}
			if len(entries) == 0 {
				_, err := root.Client.PutObject(ctx, &s3.PutObjectInput{
					Bucket:        aws.String(root.Bucket),
					Key:           aws.String(key + "/"),
					Body:          strings.NewReader(""),
					ContentLength: aws.Int64(0),
				})
				return err
			}
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return root.Upload(ctx, key, f, -1, nil)
	})
}
