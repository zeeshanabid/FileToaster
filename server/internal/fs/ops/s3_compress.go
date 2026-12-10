// S3-aware compress operation: packs selections from local or S3 roots into
// a single archive. S3 sources are downloaded into a temporary workspace
// under tmp_dir first, the archive is built with the same stdlib writers as
// the local compress, and the result is uploaded back to S3 (or written in
// place for local sources). The workspace is always cleaned up.
package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// CompressErrMixedStorage is returned when a compress selection mixes local
// and S3 sources: a single in-place archive cannot be named after a common
// folder across two storage types.
var CompressErrMixedStorage = errors.New("cannot mix local and s3 sources in one archive")

// S3CompressPlan is a validated, resolved set of sources and the single
// archive to write for them. Dest is a resolved local path or /s3/... virtual
// path; DestKind says which.
type S3CompressPlan struct {
	Sources          []S3CompressSource `json:"sources"`
	Dest             string             `json:"dest"`
	DestKind         string             `json:"destKind"`
	Format           string             `json:"format"`
	CompressionLevel int                `json:"compressionLevel"`
}

// S3CompressSource is one source selected for compression: its resolved path
// (local) or virtual path (S3), whether it is a directory, and the Prefix its
// entries are rooted at inside the archive.
type S3CompressSource struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	IsDir  bool   `json:"isDir"`
	Prefix string `json:"prefix"`
}

// S3CompressResolve validates the request, resolves every source against the
// local and S3 roots, and derives the single in-place archive path. Archive
// naming mirrors the local compress: a single source is named after its own
// stem, several sources after their common folder's stem, and an existing
// target is renumbered (" (1)", …) so nothing is overwritten. All sources
// must share a storage kind.
func S3CompressResolve(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, paths []string, format string, compressionLevel int) (*S3CompressPlan, error) {
	paths = uniqueTrim(paths)
	if len(paths) == 0 {
		return nil, ErrEmptyPaths
	}
	format = strings.TrimSpace(format)
	if !isSupportedArchiveFormat(format) {
		return nil, CompressArchiveFormatUnsupported
	}
	if compressionLevel < 0 {
		compressionLevel = 0
	}
	if compressionLevel > 9 {
		compressionLevel = 9
	}

	srcs := make([]compressSrc, 0, len(paths))
	kind := ""
	for _, p := range paths {
		ep, err := resolveSourceEndpoint(ctx, localRoots, s3Roots, p)
		if err != nil {
			return nil, err
		}
		if kind == "" {
			kind = ep.kind
		} else if kind != ep.kind {
			return nil, CompressErrMixedStorage
		}
		isDir, err := endpointIsDir(ctx, ep)
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, compressSrc{ep: ep, isDir: isDir})
	}
	// Reject a selection containing a path inside another selected path.
	for i := range srcs {
		for j := range srcs {
			if i == j {
				continue
			}
			if endpointsOverlap(srcs[i].ep, srcs[j].ep) {
				return nil, fmt.Errorf("%w", CompressErrOverlappingSelection)
			}
		}
	}

	ext := archiveExt(format)
	plan := &S3CompressPlan{Format: format, CompressionLevel: compressionLevel, DestKind: kind}
	for _, s := range srcs {
		prefix := ""
		if s.isDir {
			prefix = baseOfEndpoint(s.ep) + "/"
		}
		plan.Sources = append(plan.Sources, S3CompressSource{
			Path: s.ep.path, Kind: s.ep.kind, IsDir: s.isDir, Prefix: prefix,
		})
	}

	// Derive the archive path in place: next to the source(s).
	if len(srcs) == 1 {
		s := srcs[0]
		dir := parentEndpoint(s.ep)
		stem := stemOfEndpoint(s.ep)
		key, root, err := uniqueArchiveFor(ctx, dir, stem+ext, stem, ext)
		if err != nil {
			return nil, err
		}
		if root != nil {
			key = root.VirtualPath(key)
		}
		plan.Dest = key
		return plan, nil
	}
	common, err := commonParentFor(ctx, localRoots, s3Roots, srcs)
	if err != nil {
		return nil, err
	}
	stem := stemOfEndpoint(common)
	key, root, err := uniqueArchiveFor(ctx, common, stem+ext, stem, ext)
	if err != nil {
		return nil, err
	}
	if root != nil {
		key = root.VirtualPath(key)
	}
	plan.Dest = key
	return plan, nil
}

// parentEndpoint returns the endpoint whose path is the parent folder of ep:
// the local directory of a path, or the key directory of an object key.
func parentEndpoint(ep endpoint) endpoint {
	if ep.kind == KindS3 {
		return s3Endpoint(ep.root, s3Dir(ep.key))
	}
	return localEndpoint(filepath.Dir(ep.path))
}

// baseOfEndpoint returns the display base name of an endpoint's path/key.
func baseOfEndpoint(ep endpoint) string {
	if ep.kind == KindS3 {
		return s3Base(ep.key)
	}
	return filepath.Base(ep.path)
}

// stemOfEndpoint returns the endpoint's base name with its extension removed.
func stemOfEndpoint(ep endpoint) string {
	base := baseOfEndpoint(ep)
	return strings.TrimSuffix(base, extOf(base))
}

// extOf returns the extension of a name (including the dot), "" when none.
func extOf(name string) string {
	if ep := strings.LastIndex(name, "."); ep > 0 {
		return name[ep:]
	}
	return ""
}

// compressSrc is one resolved compress source with its kind.
type compressSrc struct {
	ep    endpoint
	isDir bool
}

// commonParentFor returns the deepest endpoint containing every source: the
// local common directory or the S3 common key prefix. Sources with no common
// folder are rejected with CompressErrDifferentDirectories.
func commonParentFor(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, srcs []compressSrc) (endpoint, error) {
	if srcs[0].ep.kind == KindLocal {
		paths := make([]string, 0, len(srcs))
		for _, s := range srcs {
			paths = append(paths, s.ep.path)
		}
		common := commonParentDir(paths)
		if common == "" || common == string(filepath.Separator) || !localRoots.Contained(common) {
			return endpoint{}, fmt.Errorf("%w", CompressErrDifferentDirectories)
		}
		return localEndpoint(common), nil
	}
	// S3: common key prefix of the sources' containing folders.
	folders := make([]string, 0, len(srcs))
	for _, s := range srcs {
		folder := strings.Trim(s.ep.key, "/")
		if !s.isDir {
			folder = s3Dir(folder)
		}
		folders = append(folders, folder)
	}
	parts := strings.Split(folders[0], "/")
	for _, f := range folders[1:] {
		cur := strings.Split(f, "/")
		limit := len(cur)
		if len(parts) < limit {
			limit = len(parts)
		}
		k := 0
		for k < limit && parts[k] == cur[k] {
			k++
		}
		parts = parts[:k]
	}
	// Drop the last segment: the archive sits in the common parent folder,
	// not inside the sources' own folder.
	if len(parts) == 0 {
		return endpoint{}, fmt.Errorf("%w", CompressErrDifferentDirectories)
	}
	if parts[0] == "" {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return endpoint{}, fmt.Errorf("%w", CompressErrDifferentDirectories)
	}
	return s3Endpoint(srcs[0].ep.root, strings.Join(parts, "/")), nil
}

// uniqueArchiveFor returns base if free, else renumbered " (1)", " (2)", …,
// for a local or S3 destination. For S3 destinations it also returns the
// root so the caller can build the virtual path; for local it returns nil.
func uniqueArchiveFor(ctx context.Context, dir endpoint, base, stem, ext string) (string, *s3fs.Root, error) {
	if dir.kind == KindS3 {
		candidate := s3Join(dir.key, base)
		key, err := s3UniqueArchive(ctx, dir.root, candidate, stem, ext)
		return key, dir.root, err
	}
	candidate := filepath.Join(dir.path, base)
	if _, err := os.Stat(candidate); err != nil {
		return candidate, nil, nil
	}
	n := 1
	for {
		cand := filepath.Join(dir.path, stem+" ("+fmt.Sprint(n)+")"+ext)
		if _, err := os.Stat(cand); err != nil {
			return cand, nil, nil
		}
		n++
	}
}

// S3CompressRun executes the plan: S3 sources are materialized into a
// temporary workspace under tmp_dir, the archive is written there with the
// shared archive writers, then uploaded to the S3 destination (or left in
// place for local destinations). The workspace is removed when the run ends.
func S3CompressRun(ctx context.Context, plan *S3CompressPlan, prog *task.Progression, cfg *S3CopyConfig, localRoots *fs.Roots, s3Roots *s3fs.Roots) error {
	if len(plan.Sources) == 0 {
		return errors.New("no sources to compress")
	}
	if cfg == nil || strings.TrimSpace(cfg.TmpDir) == "" {
		return errors.New("s3 compress requires a tmp_dir")
	}

	var totalBytes int64
	var totalFiles int
	for _, s := range plan.Sources {
		ep, err := resolveEndpoint(ctx, localRoots, s3Roots, s.Path, s.Kind)
		if err != nil {
			return err
		}
		b, f, err := measureEndpoint(ctx, ep)
		if err != nil {
			return err
		}
		totalBytes += b
		totalFiles += f
	}
	prog.SetTotal(totalBytes, totalFiles)

	work, err := os.MkdirTemp(cfg.TmpDir, "filetoaster-s3compress-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// Materialize S3 sources into the workspace; local sources are used as-is.
	localSources := make([]ResolvedSource, 0, len(plan.Sources))
	for i, s := range plan.Sources {
		if s.Kind == KindLocal {
			localSources = append(localSources, ResolvedSource{Path: s.Path, IsDir: s.IsDir, Prefix: s.Prefix})
			continue
		}
		root, key, err := s3Roots.Resolve(s.Path)
		if err != nil {
			return err
		}
		base := s3Base(key)
		dstDir := filepath.Join(work, fmt.Sprintf("src%d", i), base)
		if s.IsDir {
			if err := materializeS3Dir(ctx, root, key, dstDir); err != nil {
				return err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(dstDir), 0o755); err != nil {
				return err
			}
			if err := materializeS3File(ctx, root, key, dstDir); err != nil {
				return err
			}
		}
		localSources = append(localSources, ResolvedSource{Path: dstDir, IsDir: s.IsDir, Prefix: s.Prefix})
	}

	// Write the archive into the workspace with the shared writers.
	archivePath := filepath.Join(work, "archive"+archiveExt(plan.Format))
	f, err := os.OpenFile(archivePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	tmpPlan := &CompressPlan{Dest: archivePath, Format: plan.Format, CompressionLevel: plan.CompressionLevel}
	a := newArchive(tmpPlan, f)
	buf := make([]byte, cfg.BufferSize)
	for _, src := range localSources {
		if err := ctx.Err(); err != nil {
			f.Close()
			return err
		}
		if err := a.walk(ctx, src.Path, src.Prefix, archivePath, prog, buf); err != nil {
			f.Close()
			return err
		}
	}
	if err := a.close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Publish: upload to S3 or move into place locally.
	if plan.DestKind == KindS3 {
		root, destKey, err := s3Roots.Resolve(plan.Dest)
		if err != nil {
			return err
		}
		in, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		return root.Upload(ctx, destKey, in, info.Size(), nil)
	}
	if err := os.MkdirAll(filepath.Dir(plan.Dest), 0o755); err != nil {
		return err
	}
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(plan.Dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return nil
}

// materializeS3File downloads one S3 object to a local file.
func materializeS3File(ctx context.Context, root *s3fs.Root, key, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	return root.Download(ctx, key, f, nil)
}

// materializeS3Dir downloads every object under an S3 prefix into a local
// directory, preserving the relative structure.
func materializeS3Dir(ctx context.Context, root *s3fs.Root, key, dstDir string) error {
	prefix := root.ListPrefix(key)
	objs, err := root.ListAll(ctx, prefix)
	if err != nil {
		return err
	}
	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := strings.TrimPrefix(o.Key, prefix)
		if rel == "" || strings.HasSuffix(o.Key, "/") {
			// Marker: recreate an empty directory.
			if rel != "" {
				if err := os.MkdirAll(filepath.Join(dstDir, filepath.FromSlash(rel)), 0o755); err != nil {
					return err
				}
			}
			continue
		}
		if err := materializeS3File(ctx, root, o.Key, filepath.Join(dstDir, filepath.FromSlash(rel))); err != nil {
			return err
		}
	}
	return nil
}
