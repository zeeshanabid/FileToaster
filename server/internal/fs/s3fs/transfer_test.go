package s3fs

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"filetoaster/internal/config"
)

// newTestRoot builds a single-root Roots backed by the fake.
func newTestRoot(t *testing.T, f *fakeS3) *Roots {
	t.Helper()
	roots, err := NewRootsWithClients(
		[]config.S3CompatibleRoot{{Name: "b", Bucket: "bucket", AccessKey: "k", SecretKey: "s"}},
		map[string]S3API{"b": f},
	)
	if err != nil {
		t.Fatalf("NewRootsWithClients: %v", err)
	}
	return roots
}

func TestTransferListAllAndTotals(t *testing.T) {
	f := newFakeS3()
	f.putData("prod/a.txt", []byte("aaa"))
	f.putData("prod/sub/b.txt", []byte("bb"))
	f.put("prod/", 0) // marker
	root := newTestRoot(t, f).Root("b")

	objs, err := root.ListAll(context.Background(), "prod/")
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(objs) != 3 {
		t.Errorf("ListAll = %d objects, want 3 (incl. marker)", len(objs))
	}
}

func TestTransferDownloadUploadRoundTrip(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	ctx := context.Background()

	payload := strings.Repeat("x", 1000)
	var uploaded int64
	if err := root.Upload(ctx, "rt.txt", strings.NewReader(payload), int64(len(payload)), func(n int64) { uploaded += n }); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if uploaded != int64(len(payload)) {
		t.Errorf("uploaded bytes reported = %d, want %d", uploaded, len(payload))
	}
	var buf bytes.Buffer
	var downloaded int64
	if err := root.Download(ctx, "rt.txt", &buf, func(n int64) { downloaded += n }); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if buf.String() != payload {
		t.Errorf("round-trip content mismatch")
	}
	if downloaded != int64(len(payload)) {
		t.Errorf("downloaded bytes reported = %d", downloaded)
	}
}

func TestTransferUploadUnknownSize(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	payload := "unknown-size-payload"
	if err := root.Upload(context.Background(), "u.txt", strings.NewReader(payload), -1, nil); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	obj, ok := f.objects["u.txt"]
	if !ok || obj.size != int64(len(payload)) {
		t.Errorf("object = %+v", obj)
	}
}

func TestTransferUploadMultipart(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	// Two full parts plus a remainder: exercises part numbering and the
	// final short part.
	payload := bytes.Repeat([]byte("p"), partSize*2+123)
	var up int64
	if err := root.uploadMultipart(context.Background(), "big.bin", bytes.NewReader(payload), func(n int64) { up += n }); err != nil {
		t.Fatalf("uploadMultipart: %v", err)
	}
	obj, ok := f.objects["big.bin"]
	if !ok {
		t.Fatal("multipart object missing")
	}
	if obj.size != int64(len(payload)) {
		t.Errorf("size = %d, want %d", obj.size, len(payload))
	}
	if !bytes.Equal(obj.data, payload) {
		t.Error("multipart content mismatch")
	}
	if up != int64(len(payload)) {
		t.Errorf("bytes reported = %d, want %d", up, len(payload))
	}
	if len(f.uploads) != 0 {
		t.Errorf("uploads not cleaned: %v", f.uploads)
	}
}

func TestTransferUploadMultipartEmpty(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	// An empty stream cannot become a multipart object (S3 requires at least
	// one part); Upload must fall back to a zero-byte PutObject.
	if err := root.uploadMultipart(context.Background(), "empty.bin", strings.NewReader(""), nil); err != nil {
		t.Fatalf("uploadMultipart: %v", err)
	}
	obj, ok := f.objects["empty.bin"]
	if !ok {
		t.Fatal("empty object missing")
	}
	if obj.size != 0 {
		t.Errorf("size = %d, want 0", obj.size)
	}
}

func TestTransferCopyObjectBetweenMultipartProgress(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	ctx := context.Background()

	// Above multipartThreshold so the multipart copy path is exercised:
	// two full parts plus a remainder.
	payload := bytes.Repeat([]byte("c"), multipartThreshold+partSize+123)
	f.putData("src/big.bin", payload)

	var copied int64
	if err := CopyObjectBetween(ctx, root, root, "src/big.bin", "dst/big.bin", int64(len(payload)), func(n int64) { copied += n }); err != nil {
		t.Fatalf("CopyObjectBetween: %v", err)
	}
	obj, ok := f.objects["dst/big.bin"]
	if !ok {
		t.Fatal("copied object missing")
	}
	if obj.size != int64(len(payload)) {
		t.Errorf("size = %d, want %d", obj.size, len(payload))
	}
	if !bytes.Equal(obj.data, payload) {
		t.Error("copied content mismatch")
	}
	if copied != int64(len(payload)) {
		t.Errorf("bytes reported = %d, want %d", copied, len(payload))
	}
	if len(f.uploads) != 0 {
		t.Errorf("uploads not cleaned: %v", f.uploads)
	}
}

func TestTransferCopyObjectBetweenSmallUsesCopyObject(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	ctx := context.Background()

	f.putData("src/small.bin", []byte("tiny"))

	var copied int64
	if err := CopyObjectBetween(ctx, root, root, "src/small.bin", "dst/small.bin", 4, func(n int64) { copied += n }); err != nil {
		t.Fatalf("CopyObjectBetween: %v", err)
	}
	obj, ok := f.objects["dst/small.bin"]
	if !ok {
		t.Fatal("copied object missing")
	}
	if !bytes.Equal(obj.data, []byte("tiny")) {
		t.Error("copied content mismatch")
	}
	// Single CopyObject path reports no incremental bytes.
	if copied != 0 {
		t.Errorf("bytes reported = %d, want 0 for small copy", copied)
	}
}

func TestTransferDeleteKeys(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	f.putData("a", []byte("1"))
	f.putData("b", []byte("2"))
	f.putData("c", []byte("3"))
	if err := root.DeleteKeys(context.Background(), []string{"a", "b", "c", "missing"}); err != nil {
		t.Fatalf("DeleteKeys: %v", err)
	}
	if len(f.objects) != 0 {
		t.Errorf("objects remaining: %v", f.objects)
	}
}

func TestTransferExistsAndHeadSize(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	f.putData("e.txt", []byte("12345"))

	ok, err := root.Exists(context.Background(), "e.txt")
	if err != nil || !ok {
		t.Errorf("Exists = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = root.Exists(context.Background(), "nope")
	if err != nil || ok {
		t.Errorf("Exists(missing) = (%v, %v), want (false, nil)", ok, err)
	}
	size, err := root.HeadSize(context.Background(), "e.txt")
	if err != nil || size != 5 {
		t.Errorf("HeadSize = (%d, %v), want (5, nil)", size, err)
	}
	size, err = root.HeadSize(context.Background(), "nope")
	if err != nil || size != -1 {
		t.Errorf("HeadSize(missing) = (%d, %v), want (-1, nil)", size, err)
	}
}

func TestTransferHasChildren(t *testing.T) {
	f := newFakeS3()
	root := newTestRoot(t, f).Root("b")
	f.putData("dir/a.txt", []byte("a"))

	has, err := root.HasChildren(context.Background(), "dir")
	if err != nil || !has {
		t.Errorf("HasChildren = (%v, %v), want (true, nil)", has, err)
	}
	has, err = root.HasChildren(context.Background(), "empty")
	if err != nil || has {
		t.Errorf("HasChildren(empty) = (%v, %v), want (false, nil)", has, err)
	}
}
