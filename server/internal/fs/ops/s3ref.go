// This file holds the shared helpers the S3 task operations use to classify
// and resolve paths that may live on local roots or S3 roots, and to move
// between virtual paths (/s3/{root}/...) and object keys. The operations in
// s3_copy.go, s3_move.go, s3_delete.go, s3_upload.go, s3_compress.go,
// s3_decompress.go and s3_search.go build on these.
package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
)

// Storage kinds carried by S3-aware plans. A plan item records which kind its
// source and destination are so Run can pick the transfer strategy.
const (
	KindLocal = "local"
	KindS3    = "s3"
)

// IsS3Path reports whether p is an S3 virtual path (/s3/...).
func IsS3Path(p string) bool {
	return strings.HasPrefix(p, s3fs.VirtualPrefix)
}

// s3Ref is a resolved S3 target: its root, object key, and whether the key
// denotes a directory (root, marker object, or prefix with children).
type s3Ref struct {
	Root  *s3fs.Root
	Key   string
	IsDir bool
}

// resolveS3Path resolves a virtual path against the S3 roots and classifies
// it. A missing target returns s3fs.ErrNotFound.
func resolveS3Path(ctx context.Context, s3Roots *s3fs.Roots, p string) (s3Ref, error) {
	root, key, err := s3Roots.Resolve(p)
	if err != nil {
		return s3Ref{}, err
	}
	if key == "" || strings.HasSuffix(key, "/") {
		return s3Ref{Root: root, Key: key, IsDir: true}, nil
	}
	size, err := root.HeadSize(ctx, key)
	if err != nil {
		return s3Ref{}, err
	}
	if size >= 0 {
		return s3Ref{Root: root, Key: key, IsDir: false}, nil
	}
	has, err := root.HasChildren(ctx, key)
	if err != nil {
		return s3Ref{}, err
	}
	if has {
		return s3Ref{Root: root, Key: key, IsDir: true}, nil
	}
	marker, err := root.Exists(ctx, key+"/")
	if err != nil {
		return s3Ref{}, err
	}
	if marker {
		return s3Ref{Root: root, Key: key, IsDir: true}, nil
	}
	return s3Ref{}, fmt.Errorf("%w: %q", s3fs.ErrNotFound, p)
}

// resolveS3Dest resolves an S3 destination that may not exist yet (a fresh
// directory to paste into). Containment and traversal are enforced by
// s3fs.Roots.Resolve; the bool return reports whether the destination exists
// as a file (an invalid paste target).
func resolveS3Dest(ctx context.Context, s3Roots *s3fs.Roots, p string) (ref s3Ref, destIsFile bool, err error) {
	ref, err = resolveS3Path(ctx, s3Roots, p)
	if err != nil {
		if errors.Is(err, s3fs.ErrNotFound) {
			// Missing: treat as a new directory target.
			root, key, rerr := s3Roots.Resolve(p)
			if rerr != nil {
				return s3Ref{}, false, rerr
			}
			return s3Ref{Root: root, Key: key, IsDir: true}, false, nil
		}
		return s3Ref{}, false, err
	}
	return ref, !ref.IsDir, nil
}

// s3Join joins a directory key and a child name with "/" (the S3 key
// separator), tolerating empty directories and stray separators.
func s3Join(dir, name string) string {
	dir = strings.Trim(dir, "/")
	name = strings.Trim(name, "/")
	switch {
	case dir == "":
		return name
	case name == "":
		return dir
	default:
		return dir + "/" + name
	}
}

// s3Base returns the last segment of an object key.
func s3Base(key string) string {
	key = strings.TrimSuffix(strings.Trim(key, "/"), "/")
	if key == "" {
		return ""
	}
	return path.Base(key)
}

// s3Dir returns the directory part of an object key ("" for a top-level key).
func s3Dir(key string) string {
	key = strings.Trim(key, "/")
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i]
	}
	return ""
}

// s3UniqueKey returns key when it is free (no object and no children), else
// key with " (copy)" inserted before the extension, then " (copy) 1", " (copy) 2",
// …, mirroring the local uniqueDest convention so an S3 copy never clobbers.
func s3UniqueKey(ctx context.Context, root *s3fs.Root, key string) (string, error) {
	free := func(k string) bool {
		ok, err := root.Exists(ctx, k)
		if err != nil || ok {
			return false
		}
		has, err := root.HasChildren(ctx, k)
		return err == nil && !has
	}
	if free(key) {
		return key, nil
	}
	cand := withCopyName(key)
	if free(cand) {
		return cand, nil
	}
	n := 1
	for {
		cand = numberedCopyName(key, n)
		if free(cand) {
			return cand, nil
		}
		n++
	}
}

// s3UniqueArchive returns base when free, else base renumbered " (1)", " (2)",
// … before its extension, mirroring uniqueArchiveName for S3 keys.
func s3UniqueArchive(ctx context.Context, root *s3fs.Root, base, stem, ext string) (string, error) {
	free := func(k string) bool {
		ok, err := root.Exists(ctx, k)
		if err != nil || ok {
			return false
		}
		has, err := root.HasChildren(ctx, k)
		return err == nil && !has
	}
	if free(base) {
		return base, nil
	}
	n := 1
	for {
		cand := s3Join(s3Dir(base), stem+" ("+strconv.Itoa(n)+")"+ext)
		if free(cand) {
			return cand, nil
		}
		n++
	}
}

// resolveAny classifies and resolves p against the local roots or the S3
// roots, returning the resolved path/key and kind. Local paths are resolved
// and must exist; S3 paths follow resolveS3Path.
func resolveAny(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, p string) (resolved string, kind string, isDir bool, err error) {
	if IsS3Path(p) {
		if s3Roots == nil {
			return "", "", false, s3fs.ErrOutsideRoots
		}
		ref, err := resolveS3Path(ctx, s3Roots, p)
		if err != nil {
			return "", "", false, err
		}
		return p, KindS3, ref.IsDir, nil
	}
	if localRoots == nil {
		return "", "", false, fs.ErrOutsideRoots
	}
	resolved, err = localRoots.Resolve(p)
	if err != nil {
		return "", "", false, err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", "", false, err
	}
	return resolved, KindLocal, info.IsDir(), nil
}

// sameS3Target reports whether two S3 roots address the same storage: same
// bucket and endpoint means server-side CopyObject is valid between them.
func sameS3Target(a, b *s3fs.Root) bool {
	return a.Bucket == b.Bucket && a.Endpoint == b.Endpoint
}
