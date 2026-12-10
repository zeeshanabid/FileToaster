// S3-aware move operation: relocates selections between local roots, S3
// roots, or across both. A move is a copy followed by removal of the source
// (S3 has no atomic rename); destination semantics mirror the local move:
// the destination is a directory, collisions overwrite, and a selection that
// contains a path inside another selected path is rejected.
package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// MoveErrEmptyPaths, ErrMoveEmptyDest, ErrSelfMove and ErrOverlappingSources
// are reused from move.go; S3 moves surface the same sentinels so the API
// layer maps them identically.

// S3MoveItem is one resolved source→destination move. Size and Files are the
// source's byte count and file count measured up front for the progress
// total; they are not serialized to the task meta.
type S3MoveItem struct {
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	SrcKind  string `json:"srcKind"`
	DstKind  string `json:"dstKind"`
	SrcIsDir bool   `json:"srcIsDir"`
	Size     int64  `json:"-"`
	Files    int    `json:"-"`
}

// S3MovePlan is a validated, resolved set of moves ready to execute.
type S3MovePlan struct {
	Items []S3MoveItem `json:"items"`
}

// S3MoveResolve validates the request and resolves every source and the
// destination against the local and S3 roots. Destination semantics mirror
// MoveResolve: the destination is treated as a directory, collisions
// overwrite (no renaming), a destination equal to or inside a source is
// rejected with ErrSelfMove, and a selection containing a path inside another
// selected path is rejected with ErrOverlappingSources.
func S3MoveResolve(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, paths []string, dest string) (*S3MovePlan, error) {
	paths = uniqueTrim(paths)
	if len(paths) == 0 {
		return nil, ErrMoveEmptyPaths
	}
	if strings.TrimSpace(dest) == "" {
		return nil, ErrMoveEmptyDest
	}

	destEP, err := resolveDestEndpoint(ctx, localRoots, s3Roots, dest)
	if err != nil {
		return nil, err
	}

	// Resolve every source up front so the overlapping-guard can compare
	// resolved paths before any destination is computed.
	srcEPs := make([]endpoint, 0, len(paths))
	for _, p := range paths {
		src, err := resolveSourceEndpoint(ctx, localRoots, s3Roots, p)
		if err != nil {
			return nil, err
		}
		srcEPs = append(srcEPs, src)
	}
	for i := range srcEPs {
		for j := range srcEPs {
			if i == j {
				continue
			}
			if endpointsOverlap(srcEPs[i], srcEPs[j]) {
				return nil, fmt.Errorf("%w", ErrOverlappingSources)
			}
		}
	}

	plan := &S3MovePlan{}
	for k, src := range srcEPs {
		srcIsDir, err := endpointIsDir(ctx, src)
		if err != nil {
			return nil, err
		}
		dst, err := moveDestFor(src, destEP, srcIsDir)
		if err != nil {
			return nil, fmt.Errorf("%w: %q", ErrSelfMove, paths[k])
		}
		size, files, err := measureEndpoint(ctx, src)
		if err != nil {
			return nil, err
		}
		plan.Items = append(plan.Items, S3MoveItem{
			Src:      src.path,
			Dst:      dst.path,
			SrcKind:  src.kind,
			DstKind:  dst.kind,
			SrcIsDir: srcIsDir,
			Size:     size,
			Files:    files,
		})
	}
	return plan, nil
}

// endpointsOverlap reports whether a is a itself or nested under b (moving a
// parent would relocate b's source).
func endpointsOverlap(a, b endpoint) bool {
	if a.kind == KindLocal && b.kind == KindLocal {
		return isInside(a.path, b.path)
	}
	if a.kind == KindS3 && b.kind == KindS3 && sameS3Target(a.root, b.root) {
		return s3KeyInside(a.key, b.key)
	}
	return false
}

// endpointIsDir reports whether an endpoint denotes a directory.
func endpointIsDir(ctx context.Context, ep endpoint) (bool, error) {
	if ep.kind == KindLocal {
		info, err := os.Lstat(ep.path)
		if err != nil {
			return false, err
		}
		return info.IsDir(), nil
	}
	if ep.key == "" || strings.HasSuffix(ep.key, "/") {
		return true, nil
	}
	size, err := ep.root.HeadSize(ctx, ep.key)
	if err != nil {
		return false, err
	}
	if size >= 0 {
		return false, nil
	}
	has, err := ep.root.HasChildren(ctx, ep.key)
	if err != nil {
		return false, err
	}
	return has, nil
}

// moveDestFor computes the overwrite destination for a source under a
// resolved destination directory, rejecting self-moves and moves into a
// path's own subtree.
func moveDestFor(src, dest endpoint, srcIsDir bool) (endpoint, error) {
	base := baseOfEndpoint(src)
	if dest.kind == KindS3 {
		dstKey := s3Join(dest.key, base)
		if src.kind == KindS3 && src.root == dest.root {
			if dstKey == src.key {
				return endpoint{}, ErrSelfMove
			}
			if srcIsDir && s3KeyInside(dstKey, src.key) {
				return endpoint{}, ErrSelfMove
			}
		}
		return s3Endpoint(dest.root, dstKey), nil
	}
	dst := filepath.Join(dest.path, base)
	if src.kind == KindLocal {
		if dst == src.path {
			return endpoint{}, ErrSelfMove
		}
		if srcIsDir && isInside(dst, src.path) {
			return endpoint{}, ErrSelfMove
		}
	}
	return localEndpoint(dst), nil
}

// S3MoveRun executes the plan: each item is copied to its destination and
// then its source is removed. The source is only deleted after a successful
// copy, so a failed move leaves the source intact. Failures are captured, not
// fatal: the rest of the selection still moves and every failure is returned
// together as an aggregated moveError. A cancelled context aborts and is
// returned immediately.
func S3MoveRun(ctx context.Context, plan *S3MovePlan, prog *task.Progression, cfg *S3CopyConfig, localRoots *fs.Roots, s3Roots *s3fs.Roots) error {
	if len(plan.Items) == 0 {
		return errors.New("no items to move")
	}
	var totalBytes int64
	var totalFiles int
	for _, it := range plan.Items {
		totalBytes += it.Size
		totalFiles += it.Files
	}
	prog.SetTotal(totalBytes, totalFiles)

	relay := &s3Relay{cfg: cfg}
	defer relay.Cleanup()

	var errs []error
	for _, it := range plan.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		src, err := resolveEndpoint(ctx, localRoots, s3Roots, it.Src, it.SrcKind)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Src, err))
			continue
		}
		dst, err := resolveEndpoint(ctx, localRoots, s3Roots, it.Dst, it.DstKind)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Src, err))
			continue
		}
		if err := copyEndpoint(ctx, src, dst, it.SrcIsDir, prog, cfg, relay); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Src, err))
			continue
		}
		if err := removeEndpoint(ctx, s3Roots, src); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", it.Src, err))
			continue
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return &moveError{total: len(plan.Items), failed: len(errs), lines: errorLines(errs)}
}

// removeEndpoint deletes a moved-away source: a local path is removed with
// RemoveAll; an S3 object is deleted directly and an S3 "directory" by
// deleting every object under its prefix in batches.
func removeEndpoint(ctx context.Context, s3Roots *s3fs.Roots, ep endpoint) error {
	if ep.kind == KindLocal {
		return os.RemoveAll(ep.path)
	}
	if ep.key == "" {
		return errors.New("cannot delete an s3 root")
	}
	if !strings.HasSuffix(ep.key, "/") {
		size, err := ep.root.HeadSize(ctx, ep.key)
		if err != nil {
			return err
		}
		if size < 0 {
			has, err := ep.root.HasChildren(ctx, ep.key)
			if err != nil {
				return err
			}
			if !has {
				return fmt.Errorf("%w: %q", s3fs.ErrNotFound, ep.path)
			}
		}
	}
	prefix := ep.root.ListPrefix(ep.key)
	objs, err := ep.root.ListAll(ctx, prefix)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(objs))
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	if len(keys) == 0 {
		// A single object whose key does not carry the prefix form.
		keys = append(keys, ep.key)
	}
	return ep.root.DeleteKeys(ctx, keys)
}
