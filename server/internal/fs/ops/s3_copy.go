// S3-aware copy operation: copies selections from local roots, S3 roots, or
// across both, with the same paste semantics as the local copy (destination
// is a directory, names are made unique with " (copy)" suffixes). S3→S3
// copies within one bucket+endpoint use server-side CopyObject; anything
// crossing endpoints or storage types streams through the client, relaying
// through a temporary file under tmp_dir when endpoints differ.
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

// S3CopyConfig holds configuration for the S3-aware copy operation.
type S3CopyConfig struct {
	// BufferSize is the per-file stream buffer size in bytes.
	BufferSize int64
	// TmpDir is the staging directory used for cross-endpoint relays.
	TmpDir string
}

// DefaultS3CopyConfig returns the default S3 copy configuration.
func DefaultS3CopyConfig() *S3CopyConfig {
	return &S3CopyConfig{BufferSize: copyBufferSize}
}

// S3CopyItem is one resolved source→destination copy. Src and Dst are
// resolved paths: absolute local paths or /s3/... virtual paths. The kinds
// drive the transfer strategy in S3CopyRun.
type S3CopyItem struct {
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	SrcKind  string `json:"srcKind"`
	DstKind  string `json:"dstKind"`
	SrcIsDir bool   `json:"srcIsDir"`
}

// S3CopyPlan is a validated, resolved set of copies ready to execute.
type S3CopyPlan struct {
	Items []S3CopyItem `json:"items"`
}

// endpoint is a resolved copy target: a local path or an S3 root + object
// key. Virtual paths are derived from the root so keys and paths never mix.
type endpoint struct {
	kind string
	path string // local absolute path or S3 virtual path
	root *s3fs.Root
	key  string // S3 object key ("" for the root itself)
}

func localEndpoint(p string) endpoint { return endpoint{kind: KindLocal, path: p} }

func s3Endpoint(root *s3fs.Root, key string) endpoint {
	return endpoint{kind: KindS3, path: root.VirtualPath(key), root: root, key: key}
}

// S3CopyResolve validates the request and resolves every source and the
// destination against the local and S3 roots, returning a ready-to-execute
// plan. Destination semantics mirror the local copy: the destination is
// treated as a directory (existing or new), sources keep their basename,
// directories are nested under their own basename, and colliding targets are
// renamed (" (copy)", " (copy) 1", …) so nothing is clobbered.
func S3CopyResolve(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, paths []string, dest string) (*S3CopyPlan, error) {
	paths = uniqueTrim(paths)
	if len(paths) == 0 {
		return nil, ErrEmptyPaths
	}
	if strings.TrimSpace(dest) == "" {
		return nil, ErrEmptyDest
	}

	destEP, err := resolveDestEndpoint(ctx, localRoots, s3Roots, dest)
	if err != nil {
		return nil, err
	}

	plan := &S3CopyPlan{}
	for _, p := range paths {
		srcEP, err := resolveSourceEndpoint(ctx, localRoots, s3Roots, p)
		if err != nil {
			return nil, err
		}
		item, err := planItemForEndpoint(ctx, localRoots, s3Roots, srcEP, destEP)
		if err != nil {
			return nil, err
		}
		plan.Items = append(plan.Items, item)
	}
	return plan, nil
}

// resolveSourceEndpoint resolves one source path to an endpoint, classifying
// it as file or directory.
func resolveSourceEndpoint(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, p string) (endpoint, error) {
	if IsS3Path(p) {
		if s3Roots == nil {
			return endpoint{}, s3fs.ErrOutsideRoots
		}
		ref, err := resolveS3Path(ctx, s3Roots, p)
		if err != nil {
			return endpoint{}, err
		}
		return s3Endpoint(ref.Root, ref.Key), nil
	}
	if localRoots == nil {
		return endpoint{}, fs.ErrOutsideRoots
	}
	resolved, err := localRoots.Resolve(p)
	if err != nil {
		return endpoint{}, err
	}
	return localEndpoint(resolved), nil
}

// resolveDestEndpoint resolves the copy destination, which may be a local
// path or an S3 virtual path, existing or new. An existing file destination
// is rejected with ErrDestIsFile.
func resolveDestEndpoint(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, dest string) (endpoint, error) {
	if IsS3Path(dest) {
		if s3Roots == nil {
			return endpoint{}, s3fs.ErrOutsideRoots
		}
		ref, err := resolveS3Path(ctx, s3Roots, dest)
		if err != nil {
			if !errors.Is(err, s3fs.ErrNotFound) {
				return endpoint{}, err
			}
			// Missing destination: a new directory to paste into.
			root, key, rerr := s3Roots.Resolve(dest)
			if rerr != nil {
				return endpoint{}, rerr
			}
			return s3Endpoint(root, key), nil
		}
		if !ref.IsDir {
			return endpoint{}, ErrDestIsFile
		}
		return s3Endpoint(ref.Root, ref.Key), nil
	}
	if localRoots == nil {
		return endpoint{}, fs.ErrOutsideRoots
	}
	info, err := os.Lstat(dest)
	switch {
	case err == nil && info.IsDir():
		canon, rerr := localRoots.Resolve(dest)
		if rerr != nil {
			return endpoint{}, rerr
		}
		return localEndpoint(canon), nil
	case err == nil:
		return endpoint{}, ErrDestIsFile
	case os.IsNotExist(err):
		clean := filepath.Clean(dest)
		if !localRoots.Contained(clean) {
			return endpoint{}, fs.ErrOutsideRoots
		}
		return localEndpoint(clean), nil
	default:
		return endpoint{}, err
	}
}

// planItemForEndpoint computes the destination for one source under a
// resolved destination endpoint, applying the local copy's paste rules:
// sources keep their basename, a self-targeting copy is renamed, a directory
// copied into itself is rejected, and colliding targets are made unique.
func planItemForEndpoint(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, src, dest endpoint) (S3CopyItem, error) {
	item := S3CopyItem{Src: src.path, SrcKind: src.kind}
	srcIsDir, err := endpointIsDir(ctx, src)
	if err != nil {
		return item, err
	}
	item.SrcIsDir = srcIsDir
	base := baseOfEndpoint(src)

	if dest.kind == KindS3 {
		dstKey := s3Join(dest.key, base)
		if src.kind == KindS3 && src.root == dest.root {
			if dstKey == src.key {
				dstKey = withCopyName(dstKey)
			} else if srcIsDir && s3KeyInside(dstKey, src.key) {
				return item, fmt.Errorf("%w: %q", ErrSelfCopy, src.path)
			}
		}
		dstKey, err := s3UniqueKey(ctx, dest.root, dstKey)
		if err != nil {
			return item, err
		}
		dst := s3Endpoint(dest.root, dstKey)
		item.Dst, item.DstKind = dst.path, dst.kind
		return item, nil
	}

	dst := filepath.Join(dest.path, base)
	if src.kind == KindLocal {
		if dst == src.path {
			dst = withCopyName(dst)
		} else if srcIsDir && isInside(dst, src.path) {
			return item, fmt.Errorf("%w: %q", ErrSelfCopy, src.path)
		}
	}
	item.Dst = uniqueDest(dst)
	item.DstKind = KindLocal
	return item, nil
}

// s3KeyInside reports whether child equals parent or is nested under it
// (slash-separated keys).
func s3KeyInside(child, parent string) bool {
	child = strings.Trim(child, "/")
	parent = strings.Trim(parent, "/")
	if child == parent {
		return true
	}
	return strings.HasPrefix(child, parent+"/")
}

// S3CopyRun executes the plan, reporting progress through prog. Totals are
// measured up front (local stat walk or S3 listing) so the bar shows a real
// byte and file total. Cross-endpoint S3 relays stage through a temporary
// directory under cfg.TmpDir, removed when the run finishes.
func S3CopyRun(ctx context.Context, plan *S3CopyPlan, prog *task.Progression, cfg *S3CopyConfig, localRoots *fs.Roots, s3Roots *s3fs.Roots) error {
	if len(plan.Items) == 0 {
		return errors.New("no items to copy")
	}
	var totalBytes int64
	var totalFiles int
	for _, it := range plan.Items {
		src, err := resolveEndpoint(ctx, localRoots, s3Roots, it.Src, it.SrcKind)
		if err != nil {
			return err
		}
		b, f, err := measureEndpoint(ctx, src)
		if err != nil {
			return err
		}
		totalBytes += b
		totalFiles += f
	}
	prog.SetTotal(totalBytes, totalFiles)

	relay := &s3Relay{cfg: cfg}
	defer relay.Cleanup()

	for _, it := range plan.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		src, err := resolveEndpoint(ctx, localRoots, s3Roots, it.Src, it.SrcKind)
		if err != nil {
			return err
		}
		dst, err := resolveEndpoint(ctx, localRoots, s3Roots, it.Dst, it.DstKind)
		if err != nil {
			return err
		}
		if err := copyEndpoint(ctx, src, dst, it.SrcIsDir, prog, cfg, relay); err != nil {
			return err
		}
	}
	return nil
}

// resolveEndpoint rebuilds an endpoint from a serialized plan item.
func resolveEndpoint(ctx context.Context, localRoots *fs.Roots, s3Roots *s3fs.Roots, p, kind string) (endpoint, error) {
	if kind == KindS3 {
		if s3Roots == nil {
			return endpoint{}, s3fs.ErrOutsideRoots
		}
		root, key, err := s3Roots.Resolve(p)
		if err != nil {
			return endpoint{}, err
		}
		return s3Endpoint(root, key), nil
	}
	return localEndpoint(p), nil
}

// measureEndpoint returns the byte size and file count of a source endpoint.
func measureEndpoint(ctx context.Context, ep endpoint) (bytes int64, files int, err error) {
	if ep.kind == KindLocal {
		return statTarget(ep.path)
	}
	if ep.key == "" {
		objs, err := ep.root.ListAll(ctx, "")
		if err != nil {
			return 0, 0, err
		}
		b, f := listTotals(objs)
		return b, f, nil
	}
	size, err := ep.root.HeadSize(ctx, ep.key)
	if err != nil {
		return 0, 0, err
	}
	if size >= 0 {
		return size, 1, nil
	}
	objs, err := ep.root.ListAll(ctx, ep.root.ListPrefix(ep.key))
	if err != nil {
		return 0, 0, err
	}
	b, f := listTotals(objs)
	return b, f, nil
}

// listTotals sums non-marker objects into a byte count and file count.
func listTotals(objs []s3fs.Object) (bytes int64, files int) {
	for _, o := range objs {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		files++
		bytes += o.Size
	}
	return bytes, files
}

// copyEndpoint copies one source endpoint to one destination endpoint,
// recursing into directories.
func copyEndpoint(ctx context.Context, src, dst endpoint, srcIsDir bool, prog *task.Progression, cfg *S3CopyConfig, relay *s3Relay) error {
	if !srcIsDir {
		return copyFileEndpoint(ctx, src, dst, prog, cfg, relay)
	}
	return copyDirEndpoint(ctx, src, dst, prog, cfg, relay)
}

// copyDirEndpoint recursively copies a directory source into its destination.
func copyDirEndpoint(ctx context.Context, src, dst endpoint, prog *task.Progression, cfg *S3CopyConfig, relay *s3Relay) error {
	if src.kind == KindLocal {
		return filepath.WalkDir(src.path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if p == src.path {
				return nil
			}
			rel, rerr := filepath.Rel(src.path, p)
			if rerr != nil {
				return rerr
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				if dst.kind == KindS3 {
					_, err := dst.root.Client.PutObject(ctx, &s3.PutObjectInput{
						Bucket:        aws.String(dst.root.Bucket),
						Key:           aws.String(s3Join(dst.key, relSlash) + "/"),
						Body:          strings.NewReader(""),
						ContentLength: aws.Int64(0),
					})
					return err
				}
				return nil
			}
			var childDst endpoint
			if dst.kind == KindS3 {
				childDst = s3Endpoint(dst.root, s3Join(dst.key, relSlash))
			} else {
				childDst = localEndpoint(filepath.Join(dst.path, rel))
			}
			return copyFileEndpoint(ctx, localEndpoint(p), childDst, prog, cfg, relay)
		})
	}

	// S3 directory source: list every object under the prefix.
	prefix := src.root.ListPrefix(src.key)
	objs, err := src.root.ListAll(ctx, prefix)
	if err != nil {
		return err
	}
	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := strings.TrimPrefix(o.Key, prefix)
		if rel == "" {
			continue
		}
		if strings.HasSuffix(o.Key, "/") {
			// Directory marker: recreate an empty local directory, or copy
			// the marker object itself to an S3 destination.
			if dst.kind == KindLocal {
				if err := os.MkdirAll(filepath.Join(dst.path, filepath.FromSlash(rel)), 0o755); err != nil {
					return err
				}
				continue
			}
			return copyFileEndpoint(ctx, s3Endpoint(src.root, o.Key), s3Endpoint(dst.root, s3Join(dst.key, rel)), prog, cfg, relay)
		}
		var childDst endpoint
		if dst.kind == KindLocal {
			childDst = localEndpoint(filepath.Join(dst.path, filepath.FromSlash(rel)))
		} else {
			childDst = s3Endpoint(dst.root, s3Join(dst.key, rel))
		}
		if err := copyFileEndpoint(ctx, s3Endpoint(src.root, o.Key), childDst, prog, cfg, relay); err != nil {
			return err
		}
	}
	return nil
}

// copyFileEndpoint transfers one file between any combination of local and
// S3 endpoints, reporting byte and file progress.
func copyFileEndpoint(ctx context.Context, src, dst endpoint, prog *task.Progression, cfg *S3CopyConfig, relay *s3Relay) error {
	onBytes := prog.AddBytes
	switch {
	case src.kind == KindLocal && dst.kind == KindLocal:
		info, err := os.Lstat(src.path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst.path), 0o755); err != nil {
			return err
		}
		return copyFileBytes(ctx, src.path, dst.path, info, prog, make([]byte, cfg.BufferSize))
	case src.kind == KindLocal && dst.kind == KindS3:
		f, err := os.Open(src.path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if err := dst.root.Upload(ctx, dst.key, f, info.Size(), onBytes); err != nil {
			return err
		}
		prog.AddFile()
		return nil
	case src.kind == KindS3 && dst.kind == KindLocal:
		if err := os.MkdirAll(filepath.Dir(dst.path), 0o755); err != nil {
			return err
		}
		f, err := os.Create(dst.path)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := src.root.Download(ctx, src.key, f, onBytes); err != nil {
			return err
		}
		prog.AddFile()
		return nil
	default:
		return copyS3ToS3(ctx, src, dst, prog, cfg, relay)
	}
}

// copyS3ToS3 copies one object between S3 roots: server-side CopyObject when
// both roots address the same bucket and endpoint, otherwise a relay through
// a temporary file under cfg.TmpDir.
func copyS3ToS3(ctx context.Context, src, dst endpoint, prog *task.Progression, cfg *S3CopyConfig, relay *s3Relay) error {
	if sameS3Target(src.root, dst.root) {
		_, err := src.root.Client.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket:     aws.String(dst.root.Bucket),
			CopySource: aws.String(src.root.Bucket + "/" + src.key),
			Key:        aws.String(dst.key),
		})
		if err != nil {
			return err
		}
		if size, err := src.root.HeadSize(ctx, src.key); err == nil && size > 0 {
			prog.AddBytes(size)
		}
		prog.AddFile()
		return nil
	}
	// Cross-endpoint: download to a temp file, then upload.
	tmp, err := relay.File("s3copy")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := src.root.Download(ctx, src.key, f, prog.AddBytes); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	in, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := dst.root.Upload(ctx, dst.key, in, info.Size(), nil); err != nil {
		return err
	}
	prog.AddFile()
	return nil
}

// s3Relay stages temporary files under cfg.TmpDir for cross-endpoint relays,
// creating one directory per run and removing it on Cleanup.
type s3Relay struct {
	cfg  *S3CopyConfig
	dir  string
	once bool
}

// File returns the path of a new temporary file in the relay directory.
func (r *s3Relay) File(prefix string) (string, error) {
	if err := r.ensure(); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(r.dir, prefix+"-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	f.Close()
	return name, nil
}

func (r *s3Relay) ensure() error {
	if r.once {
		return nil
	}
	if r.cfg == nil || strings.TrimSpace(r.cfg.TmpDir) == "" {
		return errors.New("s3 copy relay requires a tmp_dir")
	}
	dir, err := os.MkdirTemp(r.cfg.TmpDir, "filetoaster-s3copy-*")
	if err != nil {
		return err
	}
	r.dir = dir
	r.once = true
	return nil
}

// Cleanup removes the relay directory, if it was created.
func (r *s3Relay) Cleanup() {
	if r.dir != "" {
		_ = os.RemoveAll(r.dir)
	}
}
