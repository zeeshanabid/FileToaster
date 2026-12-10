package s3fs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"filetoaster/internal/config"
)

// fakeObject is one stored object in the fake bucket.
type fakeObject struct {
	key      string
	size     int64
	modified time.Time
	data     []byte
}

// fakeUpload tracks one in-flight multipart upload.
type fakeUpload struct {
	key   string
	parts map[int32][]byte
}

// fakeS3 is an in-memory S3API implementation for unit tests. It supports the
// operations the package uses: ListObjectsV2 (with delimiter and pagination),
// HeadObject, GetObject, PutObject, CopyObject, DeleteObject, DeleteObjects,
// and the multipart upload trio.
type fakeS3 struct {
	objects map[string]fakeObject
	uploads map[string]*fakeUpload
	nextID  int
	// failCopy, when set, makes the next CopyObject fail with this error.
	failCopy error
	// failDelete, when set, makes the next DeleteObject fail with this error.
	failDelete error
	// listCalls counts ListObjectsV2 invocations.
	listCalls int
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: make(map[string]fakeObject), uploads: make(map[string]*fakeUpload)}
}

func (f *fakeS3) put(key string, size int64) {
	f.objects[key] = fakeObject{key: key, size: size, modified: time.Now(), data: make([]byte, size)}
}

func (f *fakeS3) putData(key string, data []byte) {
	f.objects[key] = fakeObject{key: key, size: int64(len(data)), modified: time.Now(), data: data}
}

func (f *fakeS3) ListObjectsV2(_ context.Context, params *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	f.listCalls++
	prefix := aws.ToString(params.Prefix)
	delimiter := aws.ToString(params.Delimiter)
	out := &s3.ListObjectsV2Output{}
	seenPrefixes := make(map[string]struct{})
	for _, obj := range f.objects {
		if !strings.HasPrefix(obj.key, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(obj.key, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				cp := prefix + rest[:i+len(delimiter)]
				if _, dup := seenPrefixes[cp]; !dup {
					seenPrefixes[cp] = struct{}{}
					out.CommonPrefixes = append(out.CommonPrefixes, s3types.CommonPrefix{Prefix: aws.String(cp)})
				}
				continue
			}
		}
		out.Contents = append(out.Contents, s3types.Object{
			Key:          aws.String(obj.key),
			Size:         aws.Int64(obj.size),
			LastModified: &obj.modified,
		})
	}
	if maxKeys := aws.ToInt32(params.MaxKeys); maxKeys > 0 &&
		(len(out.Contents)+len(out.CommonPrefixes)) > int(maxKeys) {
		out.Contents = out.Contents[:maxKeys]
		out.IsTruncated = aws.Bool(true)
		out.NextContinuationToken = aws.String("tok")
	} else {
		out.IsTruncated = aws.Bool(false)
	}
	return out, nil
}

func (f *fakeS3) HeadObject(_ context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	obj, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	return &s3.HeadObjectOutput{
		ContentLength: aws.Int64(obj.size),
		LastModified:  &obj.modified,
	}, nil
}

func (f *fakeS3) PutObject(_ context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	var data []byte
	if params.Body != nil {
		b, err := io.ReadAll(params.Body)
		if err != nil {
			return nil, err
		}
		data = b
	}
	f.objects[aws.ToString(params.Key)] = fakeObject{key: aws.ToString(params.Key), size: int64(len(data)), modified: time.Now(), data: data}
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(_ context.Context, params *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	obj, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	return &s3.GetObjectOutput{
		Body:          io.NopCloser(bytes.NewReader(obj.data)),
		ContentLength: aws.Int64(obj.size),
	}, nil
}

func (f *fakeS3) DeleteObjects(_ context.Context, params *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	if params.Delete == nil {
		return &s3.DeleteObjectsOutput{}, nil
	}
	for _, o := range params.Delete.Objects {
		delete(f.objects, aws.ToString(o.Key))
	}
	return &s3.DeleteObjectsOutput{}, nil
}

func (f *fakeS3) CreateMultipartUpload(_ context.Context, params *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.nextID++
	id := fmt.Sprintf("upload-%d", f.nextID)
	f.uploads[id] = &fakeUpload{key: aws.ToString(params.Key), parts: make(map[int32][]byte)}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String(id)}, nil
}

func (f *fakeS3) UploadPart(_ context.Context, params *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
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
	return &s3.UploadPartOutput{ETag: aws.String(fmt.Sprintf("etag-%d", aws.ToInt32(params.PartNumber)))}, nil
}

func (f *fakeS3) CompleteMultipartUpload(_ context.Context, params *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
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
	f.objects[up.key] = fakeObject{key: up.key, size: int64(len(data)), modified: time.Now(), data: data}
	delete(f.uploads, aws.ToString(params.UploadId))
	return &s3.CompleteMultipartUploadOutput{}, nil
}

func (f *fakeS3) AbortMultipartUpload(_ context.Context, params *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	delete(f.uploads, aws.ToString(params.UploadId))
	return &s3.AbortMultipartUploadOutput{}, nil
}

func (f *fakeS3) CopyObject(_ context.Context, params *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	if f.failCopy != nil {
		err := f.failCopy
		f.failCopy = nil
		return nil, err
	}
	src := aws.ToString(params.CopySource)
	// CopySource is "bucket/key"; strip everything up to the first "/".
	if i := strings.Index(src, "/"); i >= 0 {
		src = src[i+1:]
	}
	obj, ok := f.objects[src]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("source not found")}
	}
	f.objects[aws.ToString(params.Key)] = fakeObject{key: aws.ToString(params.Key), size: obj.size, modified: time.Now(), data: obj.data}
	return &s3.CopyObjectOutput{}, nil
}

func (f *fakeS3) UploadPartCopy(_ context.Context, params *s3.UploadPartCopyInput, _ ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error) {
	up, ok := f.uploads[aws.ToString(params.UploadId)]
	if !ok {
		return nil, errors.New("unknown upload")
	}
	src := aws.ToString(params.CopySource)
	if i := strings.Index(src, "/"); i >= 0 {
		src = src[i+1:]
	}
	obj, ok := f.objects[src]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("source not found")}
	}
	// Honor CopySourceRange ("bytes=start-end") by slicing the source data.
	data := obj.data
	if r := aws.ToString(params.CopySourceRange); r != "" {
		var start, end int64
		if _, err := fmt.Sscanf(r, "bytes=%d-%d", &start, &end); err == nil && start >= 0 && end >= start && end < int64(len(obj.data)) {
			data = obj.data[start : end+1]
		}
	}
	up.parts[aws.ToInt32(params.PartNumber)] = data
	return &s3.UploadPartCopyOutput{CopyPartResult: &s3types.CopyPartResult{
		ETag: aws.String(fmt.Sprintf("etag-%d", aws.ToInt32(params.PartNumber))),
	}}, nil
}

func (f *fakeS3) DeleteObject(_ context.Context, params *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	if f.failDelete != nil {
		err := f.failDelete
		f.failDelete = nil
		return nil, err
	}
	delete(f.objects, aws.ToString(params.Key))
	return &s3.DeleteObjectOutput{}, nil
}

// testRoots builds a Roots with one root backed by the fake client.
func testRoots(t *testing.T, name, prefix string, fake *fakeS3) *Roots {
	t.Helper()
	root := &Root{
		Name:   name,
		Bucket: "test-bucket",
		Prefix: prefix,
		Client: fake,
	}
	return &Roots{roots: []*Root{root}, byName: map[string]*Root{name: root}}
}

func TestResolveBasic(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	root, key, err := roots.Resolve("/__s3__/bucket/docs/a.txt")
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if root.Name != "bucket" || key != "prod/docs/a.txt" {
		t.Errorf("Resolve = (%q, %q)", root.Name, key)
	}
}

func TestResolveRootItself(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	_, key, err := roots.Resolve("/__s3__/bucket")
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if key != "prod" {
		t.Errorf("key = %q, want %q", key, "prod")
	}
}

func TestResolveRootItselfEmptyPrefix(t *testing.T) {
	roots := testRoots(t, "bucket", "", newFakeS3())
	_, key, err := roots.Resolve("/__s3__/bucket")
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if key != "" {
		t.Errorf("key = %q, want empty", key)
	}
}

func TestResolveEmptyPrefix(t *testing.T) {
	roots := testRoots(t, "bucket", "", newFakeS3())
	_, key, err := roots.Resolve("/__s3__/bucket/a/b.txt")
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if key != "a/b.txt" {
		t.Errorf("key = %q, want %q", key, "a/b.txt")
	}
}

func TestResolveRejects(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	cases := []string{
		"/local/path",              // not an S3 virtual path
		"/__s3__/unknown/x",        // unknown root
		"/__s3__/bucket/../secret", // traversal
		"/__s3__/bucket/a/../../b", // traversal mid-path
		"/__s3__/bucket/..",        // trailing traversal
		"/__s3__/bucket//x",        // handled below (cleaned, but check anyway)
	}
	for _, p := range cases {
		if _, _, err := roots.Resolve(p); err == nil {
			// Empty double-slash cleans to a valid key; only assert error
			// for the traversal and prefix cases.
			if p != "/__s3__/bucket//x" {
				t.Errorf("Resolve(%q) = nil, want error", p)
			}
		}
	}
}

func TestContained(t *testing.T) {
	root := &Root{Name: "b", Bucket: "bucket", Prefix: "prod"}
	if !root.Contained("prod") {
		t.Error("prefix itself must be contained")
	}
	if !root.Contained("prod/a/b.txt") {
		t.Error("nested key must be contained")
	}
	if root.Contained("other/x") {
		t.Error("key outside prefix must not be contained")
	}
	if root.Contained("production/x") {
		t.Error("sibling prefix must not be contained")
	}
	empty := &Root{Name: "b", Bucket: "bucket"}
	if !empty.Contained("any/key") {
		t.Error("empty prefix contains everything")
	}
	if empty.Contained("") {
		t.Error("empty key is not contained in an empty-prefix root")
	}
}

func TestVirtualPathRoundTrip(t *testing.T) {
	root := &Root{Name: "b", Bucket: "bucket", Prefix: "prod"}
	vp := root.VirtualPath("prod/docs/a.txt")
	if vp != "/__s3__/b/docs/a.txt" {
		t.Errorf("VirtualPath = %q", vp)
	}
	if root.VirtualPath("prod") != "/__s3__/b" {
		t.Errorf("VirtualPath(prefix) = %q, want /s3/b", root.VirtualPath("prod"))
	}
}

func TestListPrefix(t *testing.T) {
	root := &Root{Name: "b", Bucket: "bucket", Prefix: "prod"}
	if got := root.ListPrefix("prod/docs"); got != "prod/docs/" {
		t.Errorf("ListPrefix = %q", got)
	}
	if got := root.ListPrefix("prod"); got != "prod/" {
		t.Errorf("ListPrefix = %q", got)
	}
	if got := root.ListPrefix(""); got != "prod/" {
		t.Errorf("ListPrefix(empty) = %q", got)
	}
	emptyRoot := &Root{Name: "b", Bucket: "bucket"}
	if got := emptyRoot.ListPrefix(""); got != "" {
		t.Errorf("ListPrefix(empty, no prefix) = %q, want empty", got)
	}
}

func TestNewRootsDuplicateName(t *testing.T) {
	entries := []config.S3CompatibleRoot{
		{Name: "a", Bucket: "b1", AccessKey: "k", SecretKey: "s"},
		{Name: "a", Bucket: "b2", AccessKey: "k", SecretKey: "s"},
	}
	if _, err := NewRoots(entries); err == nil {
		t.Fatal("NewRoots = nil, want duplicate-name error")
	}
}

func TestNewRootsMissingCredentials(t *testing.T) {
	entries := []config.S3CompatibleRoot{{Name: "a", Bucket: "b1"}}
	if _, err := NewRoots(entries); err == nil {
		t.Fatal("NewRoots = nil, want missing-credentials error")
	}
}

func TestNewRootsNormalizesPrefix(t *testing.T) {
	entries := []config.S3CompatibleRoot{
		{Name: "a", Bucket: "b1", Prefix: "/prod/backups/", AccessKey: "k", SecretKey: "s"},
	}
	roots, err := NewRoots(entries)
	if err != nil {
		t.Fatalf("NewRoots = %v", err)
	}
	if got := roots.Root("a").Prefix; got != "prod/backups" {
		t.Errorf("Prefix = %q, want %q", got, "prod/backups")
	}
}

func TestList(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 10)
	fake.put("prod/b.txt", 20)
	fake.put("prod/sub/c.txt", 30)
	fake.put("prod/sub/d.txt", 40)
	fake.put("prod/", 0) // directory marker
	fake.put("outside/x.txt", 5)
	roots := testRoots(t, "bucket", "prod", fake)

	entries, err := List(context.Background(), roots, "/__s3__/bucket")
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.Name] = e.Type
	}
	if got["a.txt"] != "file" || got["b.txt"] != "file" {
		t.Errorf("top-level files missing: %v", got)
	}
	if got["sub"] != "dir" {
		t.Errorf("sub dir missing: %v", got)
	}
	if _, hasOutside := got["x.txt"]; hasOutside {
		t.Error("objects outside the prefix must not be listed")
	}
	for _, e := range entries {
		if e.Type == "file" && e.Path == "" {
			t.Error("entry path must be set")
		}
	}
}

func TestListNested(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/sub/c.txt", 30)
	fake.put("prod/sub/deep/e.txt", 40)
	roots := testRoots(t, "bucket", "prod", fake)

	entries, err := List(context.Background(), roots, "/__s3__/bucket/sub")
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2: %+v", len(entries), entries)
	}
	types := map[string]string{}
	for _, e := range entries {
		types[e.Name] = e.Type
	}
	if types["c.txt"] != "file" || types["deep"] != "dir" {
		t.Errorf("types = %v", types)
	}
}

func TestInfoFile(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 123)
	roots := testRoots(t, "bucket", "prod", fake)

	info, err := Info(context.Background(), roots, "/__s3__/bucket/a.txt")
	if err != nil {
		t.Fatalf("Info = %v", err)
	}
	if info.Type != "file" || info.Size != 123 || info.FileCount != 1 {
		t.Errorf("info = %+v", info)
	}
	if info.Path != "/__s3__/bucket/a.txt" {
		t.Errorf("Path = %q", info.Path)
	}
}

func TestInfoDir(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 10)
	fake.put("prod/sub/b.txt", 20)
	fake.put("prod/sub/deep/c.txt", 30)
	fake.put("prod/sub/", 0) // marker, not counted
	roots := testRoots(t, "bucket", "prod", fake)

	info, err := Info(context.Background(), roots, "/__s3__/bucket/sub")
	if err != nil {
		t.Fatalf("Info = %v", err)
	}
	if info.Type != "dir" {
		t.Errorf("Type = %q, want dir", info.Type)
	}
	if info.Size != 50 {
		t.Errorf("Size = %d, want 50", info.Size)
	}
	if info.FileCount != 2 {
		t.Errorf("FileCount = %d, want 2", info.FileCount)
	}
	if info.DirCount != 1 {
		t.Errorf("DirCount = %d, want 1 (deep)", info.DirCount)
	}
}

func TestInfoRoot(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 10)
	roots := testRoots(t, "bucket", "prod", fake)

	info, err := Info(context.Background(), roots, "/__s3__/bucket")
	if err != nil {
		t.Fatalf("Info = %v", err)
	}
	if info.Type != "dir" || info.Name != "bucket" || info.FileCount != 1 {
		t.Errorf("info = %+v", info)
	}
}

func TestInfoNotFound(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	_, err := Info(context.Background(), roots, "/__s3__/bucket/nope")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Info = %v, want ErrNotFound", err)
	}
}

func TestMkdir(t *testing.T) {
	fake := newFakeS3()
	roots := testRoots(t, "bucket", "prod", fake)

	if err := Mkdir(context.Background(), roots, "/__s3__/bucket", "newdir"); err != nil {
		t.Fatalf("Mkdir = %v", err)
	}
	if _, ok := fake.objects["prod/newdir/"]; !ok {
		t.Errorf("marker object not created: %v", fake.objects)
	}
}

func TestMkdirNested(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/docs/a.txt", 1)
	roots := testRoots(t, "bucket", "prod", fake)

	if err := Mkdir(context.Background(), roots, "/__s3__/bucket/docs", "sub"); err != nil {
		t.Fatalf("Mkdir = %v", err)
	}
	if _, ok := fake.objects["prod/docs/sub/"]; !ok {
		t.Errorf("marker object not created: %v", fake.objects)
	}
}

func TestMkdirExists(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/newdir/", 0)
	roots := testRoots(t, "bucket", "prod", fake)

	err := Mkdir(context.Background(), roots, "/__s3__/bucket", "newdir")
	if !errors.Is(err, ErrExists) {
		t.Errorf("Mkdir = %v, want ErrExists", err)
	}
}

func TestMkdirExistsWithChildren(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/newdir/a.txt", 1)
	roots := testRoots(t, "bucket", "prod", fake)

	err := Mkdir(context.Background(), roots, "/__s3__/bucket", "newdir")
	if !errors.Is(err, ErrExists) {
		t.Errorf("Mkdir = %v, want ErrExists (children exist)", err)
	}
}

func TestMkdirInvalidNames(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	for _, name := range []string{"", "  ", ".", "..", "a/b", `a\b`} {
		err := Mkdir(context.Background(), roots, "/__s3__/bucket", name)
		if err == nil {
			t.Errorf("Mkdir(%q) = nil, want error", name)
		}
	}
}

func TestRename(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 10)
	roots := testRoots(t, "bucket", "prod", fake)

	if err := Rename(context.Background(), roots, "b.txt", []string{"/__s3__/bucket/a.txt"}); err != nil {
		t.Fatalf("Rename = %v", err)
	}
	if _, ok := fake.objects["prod/a.txt"]; ok {
		t.Error("source must be deleted")
	}
	if obj, ok := fake.objects["prod/b.txt"]; !ok || obj.size != 10 {
		t.Errorf("destination missing or wrong: %+v", fake.objects)
	}
}

func TestRenameBatchSuffix(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 1)
	fake.put("prod/b.txt", 2)
	roots := testRoots(t, "bucket", "prod", fake)

	err := Rename(context.Background(), roots, "x", []string{"/__s3__/bucket/a.txt", "/__s3__/bucket/b.txt"})
	if err != nil {
		t.Fatalf("Rename = %v", err)
	}
	if _, ok := fake.objects["prod/x"]; !ok {
		t.Error("first path must rename to plain name")
	}
	if _, ok := fake.objects["prod/x (1)"]; !ok {
		t.Error("second path must rename with (1) suffix")
	}
}

func TestRenameConflict(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 1)
	fake.put("prod/b.txt", 2)
	roots := testRoots(t, "bucket", "prod", fake)

	err := Rename(context.Background(), roots, "b.txt", []string{"/__s3__/bucket/a.txt"})
	if !errors.Is(err, RenameExists) {
		t.Errorf("Rename = %v, want RenameExists", err)
	}
	// Source must be untouched.
	if _, ok := fake.objects["prod/a.txt"]; !ok {
		t.Error("source must remain after a conflicted rename")
	}
}

func TestRenameNoopSameName(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 1)
	roots := testRoots(t, "bucket", "prod", fake)

	if err := Rename(context.Background(), roots, "a.txt", []string{"/__s3__/bucket/a.txt"}); err != nil {
		t.Fatalf("Rename = %v, want nil for same-name rename", err)
	}
	if _, ok := fake.objects["prod/a.txt"]; !ok {
		t.Error("object must survive a no-op rename")
	}
}

func TestRenameRollbackOnCopyFailure(t *testing.T) {
	fake := newFakeS3()
	fake.put("prod/a.txt", 1)
	fake.put("prod/b.txt", 2)
	fake.failCopy = errors.New("boom")
	roots := testRoots(t, "bucket", "prod", fake)

	err := Rename(context.Background(), roots, "c.txt", []string{"/__s3__/bucket/a.txt", "/__s3__/bucket/b.txt"})
	if err == nil {
		t.Fatal("Rename = nil, want copy failure")
	}
	// Nothing may have moved: both sources and no stray destinations.
	if _, ok := fake.objects["prod/a.txt"]; !ok {
		t.Error("source a.txt must remain")
	}
	if _, ok := fake.objects["prod/b.txt"]; !ok {
		t.Error("source b.txt must remain")
	}
	if _, ok := fake.objects["prod/c.txt"]; ok {
		t.Error("no destination may exist after rollback")
	}
}

func TestRenameNoPaths(t *testing.T) {
	roots := testRoots(t, "bucket", "prod", newFakeS3())
	if err := Rename(context.Background(), roots, "x", nil); !errors.Is(err, RenameNoPaths) {
		t.Errorf("Rename = %v, want RenameNoPaths", err)
	}
}

func TestIsNotFound(t *testing.T) {
	if isNotFound(nil) {
		t.Error("nil is not not-found")
	}
	if !isNotFound(&s3types.NotFound{}) {
		t.Error("NotFound must be detected")
	}
	if !isNotFound(&s3types.NoSuchKey{}) {
		t.Error("NoSuchKey must be detected")
	}
	if isNotFound(errors.New("other")) {
		t.Error("unrelated errors are not not-found")
	}
}
