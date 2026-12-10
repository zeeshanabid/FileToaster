// This file bridges client payloads and the server-internal path
// representations. Client requests carry typed path references (see the
// pathref package): local references hold absolute paths the local fs and ops
// layers resolve and confine themselves, and S3 references hold a root name
// plus a key relative to the root's prefix. At this boundary S3 references
// become server-internal virtual identifiers (/s3/{root}/{key}) that the s3fs
// layer understands; those identifiers never appear in client payloads, and
// S3 listing entries are converted back to typed form on the way out.
package main

import (
	"fmt"
	"strings"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
)

// refResolver converts typed payload references into internal path strings.
type refResolver struct {
	local func() *fs.Roots
	s3    func() *s3fs.Roots
}

// internal converts one reference to its internal path string. Local
// references pass through untouched (the local layers resolve and confine
// them); S3 references require a configured root name and become virtual
// identifiers.
func (rr refResolver) internal(ref pathref.PathRef) (string, error) {
	if !ref.IsS3() {
		return ref.Path, nil
	}
	if rr.s3 == nil {
		return "", s3fs.ErrOutsideRoots
	}
	if rr.s3().Root(ref.Root) == nil {
		return "", fmt.Errorf("%w: %q", pathref.ErrUnknownRoot, ref.Root)
	}
	return ref.Virtual(), nil
}

// internals converts a list of references, preserving order.
func (rr refResolver) internals(refs []pathref.PathRef) ([]string, error) {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		s, err := rr.internal(ref)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// hasAnyS3 reports whether any reference denotes an S3 object.
func hasAnyS3(refs []pathref.PathRef) bool {
	for _, ref := range refs {
		if ref.IsS3() {
			return true
		}
	}
	return false
}

// typeS3Entry rewrites an S3 listing entry into typed form: Path becomes the
// key relative to the root's prefix and the entry carries the root name.
func typeS3Entry(e fs.Entry) fs.Entry {
	root, rel, ok := pathref.SplitVirtual(e.Path)
	if !ok {
		return e
	}
	e.Path = rel
	e.RootType = pathref.TypeS3
	e.Root = root
	return e
}

// typeS3FileInfos rewrites a list of S3 info results into typed form.
func typeS3FileInfos(items []fs.FileInfo) []fs.FileInfo {
	out := make([]fs.FileInfo, 0, len(items))
	for _, info := range items {
		out = append(out, typeS3FileInfo(info))
	}
	return out
}

// typeS3FileInfo rewrites one S3 info result into typed form: Path becomes
// the key relative to the root's prefix and the info carries the root name.
func typeS3FileInfo(info fs.FileInfo) fs.FileInfo {
	root, rel, ok := pathref.SplitVirtual(info.Path)
	if !ok {
		return info
	}
	info.Path = rel
	info.RootType = pathref.TypeS3
	info.Root = root
	return info
}

// s3VirtualKey returns the key relative to the root's prefix for a virtual
// identifier, or the identifier itself when it is not an S3 path.
func s3VirtualKey(v string) string {
	_, rel, ok := pathref.SplitVirtual(v)
	if !ok {
		return v
	}
	return rel
}

// trimRefPath normalizes a reference's path for echo purposes: trims
// surrounding whitespace and slashes.
func trimRefPath(p string) string {
	return strings.Trim(strings.TrimSpace(p), "/")
}
