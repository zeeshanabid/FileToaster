// S3-aware delete operation: removes selections from local roots and S3
// roots in one batch. S3 objects are deleted with the DeleteObjects batch
// API (up to 1000 keys per request); an S3 "directory" is removed by
// deleting every object under its prefix. Deleting an S3 root itself or a
// local allowed root is rejected as defense-in-depth.
package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// S3DeleteErrRootPath is returned when a resolved path equals one of the
// configured roots (local allowed root or S3 root): defense-in-depth against
// deleting the served folder or bucket root itself.
var S3DeleteErrRootPath = errors.New("cannot delete a root folder")

// S3DeleteItem is one resolved path to delete, with its storage kind.
type S3DeleteItem struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	IsDir bool   `json:"isDir"`
	Bytes int64  `json:"-"`
	Files int    `json:"-"`
}

// S3DeletePlan is a validated, resolved set of deletions ready to execute.
type S3DeletePlan struct {
	Items []S3DeleteItem `json:"items"`
}

// S3DeleteResolve validates the request and resolves every path against the
// local and S3 roots. A path that resolves to a root itself (a local allowed
// root or an S3 root) is rejected with S3DeleteErrRootPath.
func S3DeleteResolve(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, paths []string) (*S3DeletePlan, error) {
	paths = uniqueTrim(paths)
	if len(paths) == 0 {
		return nil, DeleteErrEmptyPaths
	}
	var allowed []string
	if localRoots != nil {
		allowed = localRoots.Allowed()
	}
	plan := &S3DeletePlan{}
	for _, p := range paths {
		if IsS3Path(p) {
			if s3Roots == nil {
				return nil, s3fs.ErrOutsideRoots
			}
			ref, err := resolveS3Path(ctx, s3Roots, p)
			if err != nil {
				return nil, err
			}
			if ref.Key == "" {
				return nil, fmt.Errorf("%w: %q", S3DeleteErrRootPath, p)
			}
			bytes, files, err := measureEndpoint(ctx, s3Endpoint(ref.Root, ref.Key))
			if err != nil {
				return nil, err
			}
			plan.Items = append(plan.Items, S3DeleteItem{
				Path: p, Kind: KindS3, IsDir: ref.IsDir, Bytes: bytes, Files: files,
			})
			continue
		}
		if localRoots == nil {
			return nil, fs.ErrOutsideRoots
		}
		resolved, err := localRoots.Resolve(p)
		if err != nil {
			return nil, err
		}
		if isAllowedRoot(resolved, allowed) {
			return nil, fmt.Errorf("%w: %q", S3DeleteErrRootPath, p)
		}
		bytes, files, err := statTarget(resolved)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(resolved)
		if err != nil {
			return nil, err
		}
		plan.Items = append(plan.Items, S3DeleteItem{
			Path: resolved, Kind: KindLocal, IsDir: info.IsDir(), Bytes: bytes, Files: files,
		})
	}
	return plan, nil
}

// S3DeleteRun executes the plan, removing every path and reporting progress
// through prog. S3 objects are deleted in DeleteObjects batches; per-entry
// failures are captured, not fatal, and returned together as an aggregated
// deleteError. A cancelled context aborts the walk and is returned
// immediately.
func S3DeleteRun(ctx context.Context, plan *S3DeletePlan, prog *task.Progression, s3Roots *s3fs.Roots) error {
	var totalBytes int64
	var totalFiles int
	for _, it := range plan.Items {
		totalBytes += it.Bytes
		totalFiles += it.Files
	}
	prog.SetTotal(totalBytes, totalFiles)

	var errs []error
	for _, it := range plan.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if it.Kind == KindLocal {
			if err := os.RemoveAll(it.Path); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", it.Path, err))
				continue
			}
			prog.AddBytes(it.Bytes)
			prog.AddFile()
			continue
		}
		if s3Roots == nil {
			errs = append(errs, fmt.Errorf("%s: s3 roots unavailable", it.Path))
			continue
		}
		root, key, err := s3Roots.Resolve(it.Path)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Path, err))
			continue
		}
		keys, err := deleteKeysFor(ctx, root, key)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Path, err))
			continue
		}
		if err := root.DeleteKeys(ctx, keys); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Path, err))
			continue
		}
		prog.AddBytes(it.Bytes)
		prog.AddFile()
	}
	if len(errs) == 0 {
		return nil
	}
	return &deleteError{total: totalFiles, failed: len(errs), lines: errorLines(errs)}
}

// deleteKeysFor returns every object key to delete for a path: the key
// itself for a file, or every key under the prefix (including directory
// markers) for a directory.
func deleteKeysFor(ctx context.Context, root *s3fs.Root, key string) ([]string, error) {
	if !strings.HasSuffix(key, "/") {
		size, err := root.HeadSize(ctx, key)
		if err != nil {
			return nil, err
		}
		if size >= 0 {
			return []string{key}, nil
		}
	}
	objs, err := root.ListAll(ctx, root.ListPrefix(key))
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: %q", s3fs.ErrNotFound, root.VirtualPath(key))
	}
	return keys, nil
}
