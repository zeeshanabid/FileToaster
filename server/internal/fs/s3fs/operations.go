package s3fs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"filetoaster/internal/fs"
)

// Operation error sentinels. They mirror the local fs package's sentinels so
// the API layer can map a failure to the same HTTP status and UI message
// regardless of root type.
var (
	// ErrExists signals that the directory already exists.
	ErrExists = errors.New("directory already exists")
	// ErrEmptyName signals that a required name is empty.
	ErrEmptyName = errors.New("directory name is required")
	// ErrInvalidName signals that a name is not usable as a single path element.
	ErrInvalidName = errors.New("invalid directory name")
	// ErrNoPaths signals that a batch operation received no paths.
	ErrNoPaths = errors.New("at least one path is required")
	// ErrNotFound signals that the requested object or directory does not exist.
	ErrNotFound = errors.New("path does not exist")
)

// RenameExists, RenameEmptyName, RenameInvalidName and RenameNoPaths mirror
// the fs package's rename sentinels for the same API mapping.
var (
	// RenameExists signals a rename target clash.
	RenameExists = errors.New("a file or folder with that name already exists")
	// RenameEmptyName signals an empty rename name.
	RenameEmptyName = errors.New("a rename name is required")
	// RenameInvalidName signals an unusable rename name.
	RenameInvalidName = errors.New("invalid rename name")
	// RenameNoPaths signals a rename without any source path.
	RenameNoPaths = ErrNoPaths
)

// List returns the entries directly inside the directory at virtual path
// vpath, using ListObjectsV2 with a "/" delimiter so the result is one level
// deep: CommonPrefixes become "dir" entries and objects become "file"
// entries. Zero-byte directory-marker objects (keys ending in "/") are
// skipped; the delimiter already surfaces them as CommonPrefixes.
func List(ctx context.Context, roots *Roots, vpath string) ([]fs.Entry, error) {
	root, key, err := roots.Resolve(vpath)
	if err != nil {
		return nil, err
	}
	prefix := root.ListPrefix(key)

	out := make([]fs.Entry, 0, 64)
	var token *string
	for {
		resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(root.Bucket),
			Prefix:            aws.String(prefix),
			Delimiter:         aws.String("/"),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, fmt.Errorf("could not list %q: %w", vpath, err)
		}
		for _, cp := range resp.CommonPrefixes {
			if cp.Prefix == nil {
				continue
			}
			name := strings.TrimSuffix(path.Base(strings.TrimSuffix(*cp.Prefix, "/")), "/")
			if name == "" {
				continue
			}
			out = append(out, fs.Entry{
				Path:     root.VirtualPath(strings.TrimSuffix(*cp.Prefix, "/")),
				Name:     name,
				Type:     "dir",
				Size:     0,
				Created:  time.Time{},
				Modified: time.Time{},
			})
		}
		for _, obj := range resp.Contents {
			if obj.Key == nil {
				continue
			}
			// Skip the directory marker for the listed directory itself and
			// any zero-byte "folder" placeholders: the delimiter listing
			// already reports directories via CommonPrefixes.
			if strings.HasSuffix(*obj.Key, "/") {
				continue
			}
			name := path.Base(*obj.Key)
			if name == "" {
				continue
			}
			modified := time.Time{}
			if obj.LastModified != nil {
				modified = *obj.LastModified
			}
			size := int64(0)
			if obj.Size != nil {
				size = *obj.Size
			}
			out = append(out, fs.Entry{
				Path:     root.VirtualPath(*obj.Key),
				Name:     name,
				Type:     "file",
				Size:     size,
				Created:  modified,
				Modified: modified,
			})
		}
		if resp.IsTruncated == nil || !*resp.IsTruncated {
			break
		}
		token = resp.NextContinuationToken
	}
	return out, nil
}

// Info returns the information for the object or directory at virtual path
// vpath. Files use HeadObject; directories are measured with a recursive
// ListObjectsV2 (file count, directory count, total size), mirroring the
// local fs.Info contract. S3 has no permission bits, so Perms fields are
// empty.
func Info(ctx context.Context, roots *Roots, vpath string) (fs.FileInfo, error) {
	root, key, err := roots.Resolve(vpath)
	if err != nil {
		return fs.FileInfo{}, err
	}
	if key == "" {
		// The root itself: always exists, measure recursively.
		return dirInfo(ctx, root, vpath, key)
	}
	head, err := root.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
	})
	if err == nil {
		modified := time.Time{}
		if head.LastModified != nil {
			modified = *head.LastModified
		}
		size := int64(0)
		if head.ContentLength != nil {
			size = *head.ContentLength
		}
		return fs.FileInfo{
			Path:      root.VirtualPath(key),
			Name:      path.Base(key),
			Type:      "file",
			Size:      size,
			FileCount: 1,
			DirCount:  0,
			Created:   modified,
			Modified:  modified,
		}, nil
	}
	if !isNotFound(err) {
		return fs.FileInfo{}, fmt.Errorf("could not read %q: %w", vpath, err)
	}
	// Not an object: it may be a directory (prefix with children or a
	// zero-byte marker). Verify before reporting.
	_, err = root.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key + "/"),
	})
	if err == nil {
		return dirInfo(ctx, root, vpath, key)
	}
	if !isNotFound(err) {
		return fs.FileInfo{}, fmt.Errorf("could not read %q: %w", vpath, err)
	}
	// Fall back to a prefix listing: directories without a marker object
	// still have children.
	resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(root.Bucket),
		Prefix:  aws.String(root.ListPrefix(key)),
		MaxKeys: aws.Int32(1),
	})
	if err != nil {
		return fs.FileInfo{}, fmt.Errorf("could not read %q: %w", vpath, err)
	}
	if len(resp.Contents) == 0 && len(resp.CommonPrefixes) == 0 {
		return fs.FileInfo{}, fmt.Errorf("%w: %q", ErrNotFound, vpath)
	}
	return dirInfo(ctx, root, vpath, key)
}

// dirInfo measures a directory recursively: total size of every object under
// the prefix, the number of files, and the number of distinct intermediate
// "directories". Directory-marker objects are not counted as files.
func dirInfo(ctx context.Context, root *Root, vpath, key string) (fs.FileInfo, error) {
	prefix := root.ListPrefix(key)
	var size int64
	var files int
	seenDirs := make(map[string]struct{})
	var token *string
	for {
		resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(root.Bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: token,
		})
		if err != nil {
			return fs.FileInfo{}, fmt.Errorf("could not read %q: %w", vpath, err)
		}
		for _, obj := range resp.Contents {
			if obj.Key == nil {
				continue
			}
			if strings.HasSuffix(*obj.Key, "/") {
				continue // directory marker
			}
			files++
			if obj.Size != nil {
				size += *obj.Size
			}
			// Count every intermediate directory between the listed prefix
			// and the object key.
			rel := strings.TrimPrefix(*obj.Key, prefix)
			parts := strings.Split(strings.Trim(rel, "/"), "/")
			for i := 1; i < len(parts); i++ {
				seenDirs[strings.Join(parts[:i], "/")] = struct{}{}
			}
		}
		if resp.IsTruncated == nil || !*resp.IsTruncated {
			break
		}
		token = resp.NextContinuationToken
	}
	modified := time.Time{}
	return fs.FileInfo{
		Path:      root.VirtualPath(key),
		Name:      baseOrRoot(vpath, root),
		Type:      "dir",
		Size:      size,
		FileCount: files,
		DirCount:  len(seenDirs),
		Created:   modified,
		Modified:  modified,
	}, nil
}

// baseOrRoot returns the display name for a directory path: its last segment,
// or the root name when the path is the root itself.
func baseOrRoot(vpath string, root *Root) string {
	trimmed := strings.TrimSuffix(vpath, "/")
	if trimmed == VirtualPrefix+root.Name {
		return root.Name
	}
	if b := path.Base(trimmed); b != "" && b != "." && b != "/" {
		return b
	}
	return root.Name
}

// Mkdir creates a new directory named `name` inside the directory at virtual
// path `parent`. S3 has no real directories, so the directory is represented
// by a zero-byte object whose key ends in "/". The name follows the same
// rules as the local fs.Mkdir: it may not be ".", "..", or contain a path
// separator. An existing target returns ErrExists.
func Mkdir(ctx context.Context, roots *Roots, parent, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: directory name is required", ErrEmptyName)
	}
	if invalidName(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	root, key, err := roots.Resolve(parent)
	if err != nil {
		return err
	}
	marker := root.ListPrefix(key) + name + "/"
	// Conflict check: an object with the marker key, or any child under it,
	// means the directory already exists.
	_, err = root.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(marker),
	})
	switch {
	case err == nil:
		return fmt.Errorf("%w: %q", ErrExists, name)
	case !isNotFound(err):
		return fmt.Errorf("%w: could not check %q", err, name)
	}
	resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(root.Bucket),
		Prefix:  aws.String(marker),
		MaxKeys: aws.Int32(1),
	})
	if err != nil {
		return fmt.Errorf("%w: could not check %q", err, name)
	}
	if len(resp.Contents) > 0 || len(resp.CommonPrefixes) > 0 {
		return fmt.Errorf("%w: %q", ErrExists, name)
	}
	if _, err := root.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(root.Bucket),
		Key:           aws.String(marker),
		Body:          strings.NewReader(""),
		ContentLength: aws.Int64(0),
	}); err != nil {
		return fmt.Errorf("%w: could not create the directory", err)
	}
	return nil
}

// renameOp is one planned copy+delete rename within a root.
type renameOp struct {
	root *Root
	src  string
	dst  string
}

// Rename renames the given paths within their S3 roots. The first path is
// renamed to `name`; each subsequent path receives `name (N)` for its index,
// matching the local fs.Rename behavior. S3 has no atomic rename, so each
// rename is a CopyObject followed by a DeleteObject; targets are
// conflict-checked up front and completed copies are rolled back (deleted) on
// the first failure, leaving the selection as it started.
func Rename(ctx context.Context, roots *Roots, name string, paths []string) error {
	if len(paths) == 0 {
		return RenameNoPaths
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: rename name is required", RenameEmptyName)
	}
	if invalidName(name) {
		return fmt.Errorf("%w: %q", RenameInvalidName, name)
	}

	items := make([]renameOp, 0, len(paths))
	sources := make(map[string]struct{}, len(paths))
	for i, p := range paths {
		root, key, err := roots.Resolve(p)
		if err != nil {
			return err
		}
		if key == "" {
			return fmt.Errorf("%w: cannot rename the s3 root itself", RenameInvalidName)
		}
		newName := name
		if i > 0 {
			newName = fmt.Sprintf("%s (%d)", name, i)
		}
		parent := path.Dir(key)
		if parent == "." {
			parent = ""
		}
		dst := path.Join(parent, newName)
		if !root.Contained(dst) {
			return ErrOutsideRoots
		}
		sources[key] = struct{}{}
		items = append(items, renameOp{root: root, src: key, dst: dst})
	}

	// Conflict check before any copy so a clash leaves the selection intact.
	// A target equal to its own source is a no-op.
	for _, it := range items {
		if it.dst == it.src {
			continue
		}
		if _, isSource := sources[it.dst]; isSource {
			return fmt.Errorf("%w: %q", RenameExists, path.Base(it.dst))
		}
		_, err := it.root.Client.HeadObject(ctx, &s3.HeadObjectInput{
			Bucket: aws.String(it.root.Bucket),
			Key:    aws.String(it.dst),
		})
		switch {
		case err == nil:
			return fmt.Errorf("%w: %q", RenameExists, path.Base(it.dst))
		case !isNotFound(err):
			return fmt.Errorf("%w: could not check %q", err, path.Base(it.dst))
		}
	}

	// Perform the renames (copy + delete), rolling back completed ones on the
	// first failure.
	done := make([]renameOp, 0, len(items))
	for _, it := range items {
		if it.dst == it.src {
			continue
		}
		if _, err := it.root.Client.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket:     aws.String(it.root.Bucket),
			CopySource: aws.String(it.root.Bucket + "/" + it.src),
			Key:        aws.String(it.dst),
		}); err != nil {
			rollback(ctx, done)
			return fmt.Errorf("%w: could not rename", err)
		}
		if _, err := it.root.Client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(it.root.Bucket),
			Key:    aws.String(it.src),
		}); err != nil {
			// The copy succeeded but the delete failed: remove the copy so
			// the source is not duplicated.
			_, _ = it.root.Client.DeleteObject(ctx, &s3.DeleteObjectInput{
				Bucket: aws.String(it.root.Bucket),
				Key:    aws.String(it.dst),
			})
			rollback(ctx, done)
			return fmt.Errorf("%w: could not rename", err)
		}
		done = append(done, it)
	}
	return nil
}

// rollback deletes the destination copies of already-completed renames, in
// reverse order, best-effort.
func rollback(ctx context.Context, done []renameOp) {
	for i := len(done) - 1; i >= 0; i-- {
		_, _ = done[i].root.Client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(done[i].root.Bucket),
			Key:    aws.String(done[i].dst),
		})
	}
}

// invalidName rejects a name that is ".", "..", or contains a path separator,
// backslash, or NUL — the same guard as the local fs package.
func invalidName(name string) bool {
	return name == "." || name == ".." ||
		strings.ContainsRune(name, '/') ||
		strings.ContainsRune(name, '\\') ||
		strings.ContainsRune(name, 0)
}

// isNotFound reports whether an S3 error means "object does not exist". The
// SDK surfaces this as a typed NoSuchKey/NotFound error or, for HEAD
// requests without a body, a 404 status.
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var noSuchKey *s3types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		return true
	}
	var notFound *s3types.NotFound
	if errors.As(err, &notFound) {
		return true
	}
	// HeadObject responses carry no body; the SDK reports the status via the
	// smithy APIError code.
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NotFound" {
		return true
	}
	return false
}
