package ops

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// s3FakeUpload tracks one in-flight multipart upload.
type s3FakeUpload struct {
	key   string
	parts map[int32][]byte
}

// s3Fake is a minimal in-memory S3API implementation for the ops tests.
type s3Fake struct {
	objects map[string][]byte
	uploads map[string]*s3FakeUpload
	nextID  int
	// lists records the prefixes passed to ListObjectsV2.
	lists []string
	// copies records "src>dst" for CopyObject calls.
	copies []string
}

func newS3Fake() *s3Fake {
	return &s3Fake{objects: map[string][]byte{}, uploads: map[string]*s3FakeUpload{}}
}

func (f *s3Fake) put(key string, data []byte) { f.objects[key] = data }

func (f *s3Fake) ListObjectsV2(_ context.Context, params *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	prefix := aws.ToString(params.Prefix)
	f.lists = append(f.lists, prefix)
	delimiter := aws.ToString(params.Delimiter)
	out := &s3.ListObjectsV2Output{}
	seen := map[string]struct{}{}
	for key, data := range f.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(key, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				cp := prefix + rest[:i+len(delimiter)]
				if _, dup := seen[cp]; !dup {
					seen[cp] = struct{}{}
					out.CommonPrefixes = append(out.CommonPrefixes, s3types.CommonPrefix{Prefix: aws.String(cp)})
				}
				continue
			}
		}
		out.Contents = append(out.Contents, s3types.Object{
			Key:          aws.String(key),
			Size:         aws.Int64(int64(len(data))),
			LastModified: aws.Time(time.Now()),
		})
	}
	out.IsTruncated = aws.Bool(false)
	return out, nil
}

func (f *s3Fake) HeadObject(_ context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	data, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(data)))}, nil
}

func (f *s3Fake) GetObject(_ context.Context, params *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	data, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(data)), ContentLength: aws.Int64(int64(len(data)))}, nil
}

func (f *s3Fake) PutObject(_ context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	var data []byte
	if params.Body != nil {
		b, err := io.ReadAll(params.Body)
		if err != nil {
			return nil, err
		}
		data = b
	}
	f.objects[aws.ToString(params.Key)] = data
	return &s3.PutObjectOutput{}, nil
}

func (f *s3Fake) CopyObject(_ context.Context, params *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	src := aws.ToString(params.CopySource)
	if i := strings.Index(src, "/"); i >= 0 {
		src = src[i+1:]
	}
	data, ok := f.objects[src]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("source not found")}
	}
	dst := aws.ToString(params.Key)
	f.copies = append(f.copies, src+">"+dst)
	f.objects[dst] = data
	return &s3.CopyObjectOutput{}, nil
}

func (f *s3Fake) UploadPartCopy(_ context.Context, params *s3.UploadPartCopyInput, _ ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error) {
	up, ok := f.uploads[aws.ToString(params.UploadId)]
	if !ok {
		return nil, errors.New("unknown upload")
	}
	src := aws.ToString(params.CopySource)
	if i := strings.Index(src, "/"); i >= 0 {
		src = src[i+1:]
	}
	data, ok := f.objects[src]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("source not found")}
	}
	if r := aws.ToString(params.CopySourceRange); r != "" {
		var start, end int64
		if _, err := fmt.Sscanf(r, "bytes=%d-%d", &start, &end); err == nil && start >= 0 && end >= start && end < int64(len(data)) {
			data = data[start : end+1]
		}
	}
	up.parts[aws.ToInt32(params.PartNumber)] = data
	return &s3.UploadPartCopyOutput{CopyPartResult: &s3types.CopyPartResult{
		ETag: aws.String("etag"),
	}}, nil
}

func (f *s3Fake) DeleteObject(_ context.Context, params *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	delete(f.objects, aws.ToString(params.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func (f *s3Fake) DeleteObjects(_ context.Context, params *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	if params.Delete != nil {
		for _, o := range params.Delete.Objects {
			delete(f.objects, aws.ToString(o.Key))
		}
	}
	return &s3.DeleteObjectsOutput{}, nil
}

func (f *s3Fake) CreateMultipartUpload(_ context.Context, params *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.nextID++
	id := fmt.Sprintf("up-%d", f.nextID)
	f.uploads[id] = &s3FakeUpload{key: aws.ToString(params.Key), parts: map[int32][]byte{}}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String(id)}, nil
}

func (f *s3Fake) UploadPart(_ context.Context, params *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	up, ok := f.uploads[aws.ToString(params.UploadId)]
	if !ok {
		return nil, errors.New("unknown upload")
	}
	var data []byte
	if params.Body != nil {
		b, err := io.ReadAll(params.Body)
		if err != nil {
			return nil, err
		}
		data = b
	}
	up.parts[aws.ToInt32(params.PartNumber)] = data
	return &s3.UploadPartOutput{ETag: aws.String("etag")}, nil
}

func (f *s3Fake) CompleteMultipartUpload(_ context.Context, params *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	up, ok := f.uploads[aws.ToString(params.UploadId)]
	if !ok {
		return nil, errors.New("unknown upload")
	}
	var data []byte
	if params.MultipartUpload != nil {
		for _, p := range params.MultipartUpload.Parts {
			data = append(data, up.parts[aws.ToInt32(p.PartNumber)]...)
		}
	}
	f.objects[up.key] = data
	delete(f.uploads, aws.ToString(params.UploadId))
	return &s3.CompleteMultipartUploadOutput{}, nil
}

func (f *s3Fake) AbortMultipartUpload(_ context.Context, params *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	delete(f.uploads, aws.ToString(params.UploadId))
	return &s3.AbortMultipartUploadOutput{}, nil
}

// --- helpers ---

// s3RootsFor builds S3 roots backed by the fake.
func s3RootsFor(t *testing.T, fakes map[string]*s3Fake, entries ...config.S3CompatibleRoot) *s3fs.Roots {
	t.Helper()
	clients := map[string]s3fs.S3API{}
	for _, e := range entries {
		f, ok := fakes[e.Name]
		if !ok {
			t.Fatalf("no fake for root %q", e.Name)
		}
		clients[e.Name] = f
	}
	roots, err := s3fs.NewRootsWithClients(entries, clients)
	if err != nil {
		t.Fatalf("NewRootsWithClients: %v", err)
	}
	return roots
}

func localRootsFor(t *testing.T, dirs ...string) *fs.Roots {
	t.Helper()
	return fs.NewRoots(dirs...)
}

// --- copy ---

func TestS3CopyLocalToS3File(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	plan, err := S3CopyResolve(context.Background(), lroots, roots, []string{filepath.Join(dir, "a.txt")}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.Items) != 1 || plan.Items[0].DstKind != KindS3 {
		t.Fatalf("plan = %+v", plan.Items)
	}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), lroots, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := string(f.objects["dest/a.txt"]); got != "hello" {
		t.Errorf("object dest/a.txt = %q, want hello", got)
	}
}

func TestS3CopyS3ToLocalFile(t *testing.T) {
	dir := t.TempDir()
	f := newS3Fake()
	f.put("src/a.txt", []byte("world"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	plan, err := S3CopyResolve(context.Background(), lroots, roots, []string{"/__s3__/b/src/a.txt"}, dir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), lroots, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatalf("read local: %v", err)
	}
	if string(got) != "world" {
		t.Errorf("local file = %q, want world", got)
	}
}

func TestS3CopyS3ToS3SameEndpointUsesCopy(t *testing.T) {
	f := newS3Fake()
	f.put("src/a.txt", []byte("data"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3CopyResolve(context.Background(), nil, roots, []string{"/__s3__/b/src/a.txt"}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(f.copies) != 1 || f.copies[0] != "src/a.txt>dest/a.txt" {
		t.Errorf("copies = %v, want server-side copy", f.copies)
	}
	if string(f.objects["dest/a.txt"]) != "data" {
		t.Errorf("dest object missing")
	}
}

func TestS3CopyS3ToS3ProgressReporting(t *testing.T) {
	f := newS3Fake()
	data := make([]byte, 1024)
	f.put("src/large.txt", data)
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3CopyResolve(context.Background(), nil, roots, []string{"/__s3__/b/src/large.txt"}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	prog := &task.Progression{}
	prog.SetTotal(1024, 1)

	if err := S3CopyRun(context.Background(), plan, prog, DefaultS3CopyConfig(), nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Small files (< multipartThreshold) use a single atomic CopyObject with
	// no incremental byte reporting; the file counter still advances.
	snap := prog.Snapshot()
	if snap.FilesDone != 1 {
		t.Errorf("files done = %d, want 1", snap.FilesDone)
	}
	if string(f.objects["dest/large.txt"]) != string(data) {
		t.Errorf("dest object content mismatch")
	}
}

func TestS3CopyS3ToS3CrossEndpointProgressReporting(t *testing.T) {
	tmp := t.TempDir()
	f1, f2 := newS3Fake(), newS3Fake()
	data := make([]byte, 2048) // 2 KiB
	f1.put("src/big.txt", data)
	roots := s3RootsFor(t,
		map[string]*s3Fake{"a": f1, "b": f2},
		config.S3CompatibleRoot{Name: "a", Bucket: "bucket", Endpoint: "https://a.example", AccessKey: "k", SecretKey: "s"},
		config.S3CompatibleRoot{Name: "b", Bucket: "bucket", Endpoint: "https://b.example", AccessKey: "k", SecretKey: "s"},
	)

	plan, err := S3CopyResolve(context.Background(), nil, roots, []string{"/__s3__/a/src/big.txt"}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	prog := &task.Progression{}
	prog.SetTotal(2048, 1)

	cfg := &S3CopyConfig{BufferSize: 8 << 20, TmpDir: tmp}
	if err := S3CopyRun(context.Background(), plan, prog, cfg, nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Verify progress was reported during download phase
	snap := prog.Snapshot()
	if snap.Done != 2048 {
		t.Errorf("progress done = %d, want 2048", snap.Done)
	}
	if snap.FilesDone != 1 {
		t.Errorf("files done = %d, want 1", snap.FilesDone)
	}

	// Verify data was copied
	if string(f2.objects["dest/big.txt"]) != string(data) {
		t.Errorf("dest object content mismatch")
	}
}

func TestS3CopyS3ToS3CrossEndpointRelays(t *testing.T) {
	tmp := t.TempDir()
	f1, f2 := newS3Fake(), newS3Fake()
	f1.put("src/a.txt", []byte("relay"))
	roots := s3RootsFor(t,
		map[string]*s3Fake{"a": f1, "b": f2},
		config.S3CompatibleRoot{Name: "a", Bucket: "bucket", Endpoint: "https://a.example", AccessKey: "k", SecretKey: "s"},
		config.S3CompatibleRoot{Name: "b", Bucket: "bucket", Endpoint: "https://b.example", AccessKey: "k", SecretKey: "s"},
	)

	plan, err := S3CopyResolve(context.Background(), nil, roots, []string{"/__s3__/a/src/a.txt"}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	cfg := &S3CopyConfig{BufferSize: 8 << 20, TmpDir: tmp}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, cfg, nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(f2.copies) != 0 {
		t.Errorf("cross-endpoint copy must not use CopyObject: %v", f2.copies)
	}
	if string(f2.objects["dest/a.txt"]) != "relay" {
		t.Errorf("dest object = %q", f2.objects["dest/a.txt"])
	}
	// Relay workspace cleaned up.
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 0 {
		t.Errorf("relay dir not cleaned: %v", entries)
	}
}

func TestS3CopyDirectoryLocalToS3(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "pkg", "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "pkg", "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dir, "pkg", "sub", "b.txt"), []byte("b"), 0o644)
	os.MkdirAll(filepath.Join(dir, "pkg", "empty"), 0o755)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	plan, err := S3CopyResolve(context.Background(), lroots, roots, []string{filepath.Join(dir, "pkg")}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), lroots, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["dest/pkg/a.txt"]) != "a" {
		t.Errorf("dest/pkg/a.txt = %q", f.objects["dest/pkg/a.txt"])
	}
	if string(f.objects["dest/pkg/sub/b.txt"]) != "b" {
		t.Errorf("dest/pkg/sub/b.txt = %q", f.objects["dest/pkg/sub/b.txt"])
	}
	if _, ok := f.objects["dest/pkg/empty/"]; !ok {
		t.Errorf("empty dir marker missing: %v", f.objects)
	}
}

func TestS3CopyUniqueName(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0o644)
	f := newS3Fake()
	f.put("dest/a.txt", []byte("old"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	plan, err := S3CopyResolve(context.Background(), lroots, roots, []string{filepath.Join(dir, "a.txt")}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.HasSuffix(plan.Items[0].Dst, "a (copy).txt") {
		t.Errorf("dst = %q, want (copy) suffix", plan.Items[0].Dst)
	}
	if err := S3CopyRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), lroots, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["dest/a.txt"]) != "old" {
		t.Errorf("existing object clobbered")
	}
	if string(f.objects["dest/a (copy).txt"]) != "new" {
		t.Errorf("copy object missing")
	}
}

func TestS3CopyDestIsFileRejected(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "target"), []byte("y"), 0o644)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	if _, err := S3CopyResolve(context.Background(), lroots, roots, []string{filepath.Join(dir, "a.txt")}, filepath.Join(dir, "target")); err == nil {
		t.Fatal("Resolve = nil, want ErrDestIsFile")
	}
}

// --- move ---

func TestS3MoveLocalToS3(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	os.WriteFile(src, []byte("move-me"), 0o644)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	plan, err := S3MoveResolve(context.Background(), lroots, roots, []string{src}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3MoveRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), lroots, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["dest/a.txt"]) != "move-me" {
		t.Errorf("dest object = %q", f.objects["dest/a.txt"])
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("source not removed after move")
	}
}

func TestS3MoveS3Directory(t *testing.T) {
	f := newS3Fake()
	f.put("src/pkg/a.txt", []byte("a"))
	f.put("src/pkg/sub/b.txt", []byte("b"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3MoveResolve(context.Background(), nil, roots, []string{"/__s3__/b/src/pkg"}, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3MoveRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["dest/pkg/a.txt"]) != "a" || string(f.objects["dest/pkg/sub/b.txt"]) != "b" {
		t.Errorf("objects not moved: %v", f.objects)
	}
	if _, ok := f.objects["src/pkg/a.txt"]; ok {
		t.Errorf("source dir not removed")
	}
}

func TestS3MoveSelfRejected(t *testing.T) {
	f := newS3Fake()
	f.put("dir/a.txt", []byte("a"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	if _, err := S3MoveResolve(context.Background(), nil, roots, []string{"/__s3__/b/dir"}, "/__s3__/b/dir"); err == nil {
		t.Fatal("Resolve = nil, want self-move rejection")
	}
}

func TestS3MoveOverlappingRejected(t *testing.T) {
	f := newS3Fake()
	f.put("pkg/a.txt", []byte("a"))
	f.put("pkg/sub/b.txt", []byte("b"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	_, err := S3MoveResolve(context.Background(), nil, roots, []string{"/__s3__/b/pkg", "/__s3__/b/pkg/sub"}, "/__s3__/b/dest")
	if err == nil {
		t.Fatal("Resolve = nil, want overlapping-sources rejection")
	}
}

// --- delete ---

func TestS3DeleteFileAndDir(t *testing.T) {
	f := newS3Fake()
	f.put("dir/a.txt", []byte("a"))
	f.put("dir/sub/b.txt", []byte("b"))
	f.put("keep.txt", []byte("k"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3DeleteResolve(context.Background(), nil, roots, []string{"/__s3__/b/dir", "/__s3__/b/keep.txt"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3DeleteRun(context.Background(), plan, &task.Progression{}, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(f.objects) != 0 {
		t.Errorf("objects remaining: %v", f.objects)
	}
}

func TestS3DeleteRootRejected(t *testing.T) {
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	if _, err := S3DeleteResolve(context.Background(), nil, roots, []string{"/__s3__/b"}); err == nil {
		t.Fatal("Resolve = nil, want root-delete rejection")
	}
}

func TestS3DeleteLocal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.txt")
	os.WriteFile(p, []byte("x"), 0o644)
	lroots := localRootsFor(t, dir)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3DeleteResolve(context.Background(), lroots, roots, []string{p})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := S3DeleteRun(context.Background(), plan, &task.Progression{}, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("local file not deleted")
	}
}

// --- upload finalize ---

func TestS3UploadFinalize(t *testing.T) {
	staging := t.TempDir()
	os.MkdirAll(filepath.Join(staging, "sub"), 0o755)
	os.WriteFile(filepath.Join(staging, "a.txt"), []byte("aa"), 0o644)
	os.WriteFile(filepath.Join(staging, "sub", "b.txt"), []byte("bb"), 0o644)
	os.MkdirAll(filepath.Join(staging, "empty"), 0o755)
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3UploadResolve(context.Background(), roots, staging, "/__s3__/b/dest")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Files != 2 {
		t.Errorf("Files = %d, want 2", plan.Files)
	}
	if err := S3UploadRun(context.Background(), plan, &task.Progression{}, DefaultS3CopyConfig(), roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["dest/a.txt"]) != "aa" || string(f.objects["dest/sub/b.txt"]) != "bb" {
		t.Errorf("uploaded objects = %v", f.objects)
	}
	if _, ok := f.objects["dest/empty/"]; !ok {
		t.Errorf("empty dir marker missing")
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Errorf("staging not consumed")
	}
}

// --- compress ---

func TestS3CompressS3SourceToS3(t *testing.T) {
	tmp := t.TempDir()
	f := newS3Fake()
	f.put("src/a.txt", []byte("hello"))
	f.put("src/b.txt", []byte("world!!"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3CompressResolve(context.Background(), nil, roots, []string{"/__s3__/b/src/a.txt", "/__s3__/b/src/b.txt"}, formatZip, 6)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.DestKind != KindS3 || !strings.HasSuffix(plan.Dest, "src.zip") {
		t.Errorf("plan dest = %q kind=%q", plan.Dest, plan.DestKind)
	}
	cfg := &S3CopyConfig{BufferSize: 8 << 20, TmpDir: tmp}
	if err := S3CompressRun(context.Background(), plan, &task.Progression{}, cfg, nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The archive must exist in the fake bucket under src.zip.
	var found bool
	for key := range f.objects {
		if strings.HasSuffix(key, "src.zip") {
			found = true
		}
	}
	if !found {
		t.Errorf("archive not uploaded: %v", f.objects)
	}
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 0 {
		t.Errorf("workspace not cleaned: %v", entries)
	}
}

func TestS3CompressMixedRejected(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	f := newS3Fake()
	f.put("src/b.txt", []byte("b"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	lroots := localRootsFor(t, dir)

	_, err := S3CompressResolve(context.Background(), lroots, roots, []string{filepath.Join(dir, "a.txt"), "/__s3__/b/src/b.txt"}, formatZip, 6)
	if err == nil {
		t.Fatal("Resolve = nil, want mixed-storage rejection")
	}
}

// --- decompress ---

func TestS3DecompressS3ArchiveToS3(t *testing.T) {
	tmp := t.TempDir()
	// Build a zip in memory and place it in the fake bucket.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("inner.txt")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write([]byte("content")); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	f := newS3Fake()
	f.put("src/arch.zip", buf.Bytes())
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3DecompressResolve(context.Background(), nil, roots, []string{"/__s3__/b/src/arch.zip"}, "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Format != formatZip {
		t.Errorf("Format = %q", plan.Format)
	}
	cfg := &S3CopyConfig{BufferSize: 8 << 20, TmpDir: tmp}
	if err := S3DecompressRun(context.Background(), plan, &task.Progression{}, cfg, nil, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(f.objects["src/inner.txt"]) != "content" {
		t.Errorf("extracted object = %q (objects: %v)", f.objects["src/inner.txt"], f.objects)
	}
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 0 {
		t.Errorf("workspace not cleaned: %v", entries)
	}
}

// --- search ---

func TestS3SearchMatches(t *testing.T) {
	f := newS3Fake()
	f.put("root/report.txt", []byte("r"))
	f.put("root/sub/notes.md", []byte("n"))
	f.put("root/other.bin", []byte("o"))
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})

	plan, err := S3SearchResolve(context.Background(), roots, SearchRequest{RootPath: "/__s3__/b/root", Query: "rep"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var events []string
	prog := &task.Progression{}
	prog.SetEventSink(func(name string, _ []byte) { events = append(events, name) })
	if err := S3SearchRun(context.Background(), plan, prog, roots); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var results, complete int
	for _, e := range events {
		switch e {
		case "search-result":
			results++
		case "search-complete":
			complete++
		}
	}
	if results != 1 || complete != 1 {
		t.Errorf("events = %v (results=%d complete=%d)", events, results, complete)
	}
}

func TestS3SearchEmptyCriteriaRejected(t *testing.T) {
	f := newS3Fake()
	roots := s3RootsFor(t, map[string]*s3Fake{"b": f}, config.S3CompatibleRoot{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"})
	if _, err := S3SearchResolve(context.Background(), roots, SearchRequest{RootPath: "/__s3__/b/root"}); err == nil {
		t.Fatal("Resolve = nil, want empty-criteria rejection")
	}
}
