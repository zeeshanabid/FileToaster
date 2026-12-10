package s3fs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"filetoaster/internal/config"
)

// ErrOutsideRoots signals that a requested virtual path is not contained
// within any configured S3 root.
var ErrOutsideRoots = errors.New("path is outside the s3 roots")

// VirtualPrefix is the path prefix that marks a virtual path as belonging to
// an S3 root: /__s3__/{root-name}/{object-key}. Uses a double-underscore prefix
// to avoid collision with local filesystem paths that might start with /s3/.
const VirtualPrefix = "/__s3__/"

// S3API is the subset of the AWS S3 client used by this package. Keeping it
// narrow lets the operations be unit-tested against a fake without a live
// bucket; *s3.Client satisfies it.
type S3API interface {
	ListObjectsV2(ctx context.Context, params *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFns ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	CopyObject(ctx context.Context, params *s3.CopyObjectInput, optFns ...func(*s3.Options)) (*s3.CopyObjectOutput, error)
	UploadPartCopy(ctx context.Context, params *s3.UploadPartCopyInput, optFns ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	DeleteObjects(ctx context.Context, params *s3.DeleteObjectsInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error)
	CreateMultipartUpload(ctx context.Context, params *s3.CreateMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	UploadPart(ctx context.Context, params *s3.UploadPartInput, optFns ...func(*s3.Options)) (*s3.UploadPartOutput, error)
	CompleteMultipartUpload(ctx context.Context, params *s3.CompleteMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(ctx context.Context, params *s3.AbortMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
}

// Root is one configured S3 root: a bucket, an optional key prefix, and the
// client used to reach it. Name is the identifier used in virtual paths
// (/s3/{name}/...) and must be unique across all roots.
type Root struct {
	// Name is the root's display name and virtual-path identifier.
	Name string
	// Bucket is the S3 bucket name.
	Bucket string
	// Endpoint is the custom S3-compatible endpoint URL, empty for AWS S3.
	// Two roots with the same bucket and endpoint can use server-side
	// CopyObject; anything else transfers through the client.
	Endpoint string
	// Prefix is the normalized object-key prefix (no leading/trailing slash,
	// empty for the whole bucket).
	Prefix string
	// Client talks to the bucket.
	Client S3API
}

// Roots is the set of S3 roots the server may serve. Every virtual path
// handed to an s3fs function must resolve to one of these roots.
type Roots struct {
	roots  []*Root
	byName map[string]*Root
}

// NewRoots builds the S3 root set from resolved config entries, creating one
// client per root. Entries with duplicate names are rejected: virtual paths
// key off the name, so a duplicate would make routing ambiguous.
func NewRoots(entries []config.S3CompatibleRoot) (*Roots, error) {
	clients := make(map[string]S3API, len(entries))
	for _, e := range entries {
		client, err := NewClient(e)
		if err != nil {
			return nil, err
		}
		clients[strings.TrimSpace(e.Name)] = client
	}
	return NewRootsWithClients(entries, clients)
}

// NewRootsWithClients builds the S3 root set from resolved config entries
// using the provided per-root clients (keyed by root name) instead of
// creating real AWS clients. It is the seam tests use to inject fakes; the
// production path is NewRoots.
func NewRootsWithClients(entries []config.S3CompatibleRoot, clients map[string]S3API) (*Roots, error) {
	r := &Roots{byName: make(map[string]*Root, len(entries))}
	for _, e := range entries {
		name := strings.TrimSpace(e.Name)
		if name == "" {
			return nil, errors.New("s3 root name is required")
		}
		if _, dup := r.byName[name]; dup {
			return nil, fmt.Errorf("duplicate s3 root name %q", name)
		}
		client, ok := clients[name]
		if !ok {
			return nil, fmt.Errorf("s3 root %q: no client provided", name)
		}
		root := &Root{
			Name:     name,
			Bucket:   strings.TrimSpace(e.Bucket),
			Endpoint: strings.TrimSpace(e.Endpoint),
			Prefix:   normalizePrefix(e.Prefix),
			Client:   client,
		}
		r.roots = append(r.roots, root)
		r.byName[name] = root
	}
	return r, nil
}

// normalizePrefix cleans a configured prefix: trims surrounding whitespace
// and slashes, and collapses redundant separators. An empty prefix means the
// whole bucket.
func normalizePrefix(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	return path.Clean(p)
}

// Names returns the root names in configuration order.
func (r *Roots) Names() []string {
	out := make([]string, 0, len(r.roots))
	for _, root := range r.roots {
		out = append(out, root.Name)
	}
	return out
}

// Root returns the root with the given name, or nil.
func (r *Roots) Root(name string) *Root {
	return r.byName[name]
}

// Resolve maps a virtual path (/s3/{root-name}/{object-key}) to its root and
// bucket object key. It rejects paths that do not carry the /s3/ prefix, name
// an unknown root, or try to escape the root's prefix via ".." segments. The
// root itself ("/s3/{name}") resolves to an empty key.
func (r *Roots) Resolve(vpath string) (*Root, string, error) {
	if !strings.HasPrefix(vpath, VirtualPrefix) {
		return nil, "", fmt.Errorf("%w: %q does not start with %s", ErrOutsideRoots, vpath, VirtualPrefix)
	}
	rest := strings.TrimPrefix(vpath, VirtualPrefix)
	name, key := rest, ""
	if i := strings.Index(rest, "/"); i >= 0 {
		name, key = rest[:i], rest[i+1:]
	}
	root := r.byName[name]
	if root == nil {
		return nil, "", fmt.Errorf("%w: no s3 root named %q", ErrOutsideRoots, name)
	}
	full, err := root.joinKey(key)
	if err != nil {
		return nil, "", err
	}
	// The root itself is always contained, even when its prefix is empty
	// (where Contained("") is false by design: an empty key names no object).
	if key != "" && !root.Contained(full) {
		return nil, "", fmt.Errorf("%w: %q escapes root %q", ErrOutsideRoots, vpath, name)
	}
	return root, full, nil
}

// Contained reports whether the object key lies within the root: either equal
// to the root's prefix or nested under it. Keys that climb out with ".." are
// never contained.
func (root *Root) Contained(key string) bool {
	key = path.Clean("/" + strings.TrimPrefix(key, "/"))
	key = strings.TrimPrefix(key, "/")
	if root.Prefix == "" {
		return key != "" && !strings.HasPrefix(key, "/")
	}
	return key == root.Prefix || strings.HasPrefix(key, root.Prefix+"/")
}

// joinKey combines the root's prefix with a relative object key taken from a
// virtual path, rejecting traversal (".." segments, absolute keys) and
// normalizing the result. An empty relKey yields the prefix itself (the root).
func (root *Root) joinKey(relKey string) (string, error) {
	relKey = strings.TrimSpace(relKey)
	if relKey == "" {
		return root.Prefix, nil
	}
	if strings.HasPrefix(relKey, "/") || strings.Contains(relKey, "\\") {
		return "", fmt.Errorf("%w: %q is not a valid object key", ErrOutsideRoots, relKey)
	}
	// Reject traversal before cleaning: path.Clean would silently normalize
	// ".." away, hiding an escape attempt.
	for _, seg := range strings.Split(relKey, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %q must not contain \"..\" segments", ErrOutsideRoots, relKey)
		}
	}
	cleaned := path.Clean("/" + relKey)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if root.Prefix == "" {
		return cleaned, nil
	}
	return root.Prefix + "/" + cleaned, nil
}

// VirtualPath builds the virtual path for an object key within the root. The
// key must already be contained; the result is /s3/{name}/{key-without-prefix}.
func (root *Root) VirtualPath(key string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(key, root.Prefix), "/")
	if rel == "" {
		return VirtualPrefix + root.Name
	}
	return VirtualPrefix + root.Name + "/" + rel
}

// ListPrefix returns the object-key prefix to list for a directory: the key
// itself plus a trailing slash (or the bare prefix for the root).
func (root *Root) ListPrefix(key string) string {
	if key == "" {
		if root.Prefix == "" {
			return ""
		}
		return root.Prefix + "/"
	}
	if strings.HasSuffix(key, "/") {
		return key
	}
	return key + "/"
}
