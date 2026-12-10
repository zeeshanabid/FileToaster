package main

import (
	"testing"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
)

// typedTestRoots builds a one-root S3 set backed by a fake for resolver tests.
func typedTestRoots(t *testing.T) *s3fs.Roots {
	t.Helper()
	roots, err := s3fs.NewRootsWithClients(
		[]config.S3CompatibleRoot{{Name: "mybucket", Bucket: "bucket"}},
		map[string]s3fs.S3API{"mybucket": &apiFakeS3{objects: map[string][]byte{}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return roots
}

func TestRefResolverLocalPassthrough(t *testing.T) {
	rr := refResolver{
		local: func() *fs.Roots { return fs.NewRoots("/data") },
		s3:    func() *s3fs.Roots { return typedTestRoots(t) },
	}
	got, err := rr.internal(pathref.PathRef{Type: pathref.TypeLocal, Path: "/data/a.txt"})
	if err != nil {
		t.Fatalf("internal: %v", err)
	}
	if got != "/data/a.txt" {
		t.Errorf("internal = %q, want passthrough", got)
	}
}

func TestRefResolverS3Virtual(t *testing.T) {
	rr := refResolver{
		local: func() *fs.Roots { return fs.NewRoots("/data") },
		s3:    func() *s3fs.Roots { return typedTestRoots(t) },
	}
	got, err := rr.internal(pathref.PathRef{Type: pathref.TypeS3, Root: "mybucket", Path: "dir/a.txt"})
	if err != nil {
		t.Fatalf("internal: %v", err)
	}
	if got != "/__s3__/mybucket/dir/a.txt" {
		t.Errorf("internal = %q", got)
	}
}

func TestRefResolverUnknownRoot(t *testing.T) {
	rr := refResolver{
		local: func() *fs.Roots { return fs.NewRoots("/data") },
		s3:    func() *s3fs.Roots { return typedTestRoots(t) },
	}
	if _, err := rr.internal(pathref.PathRef{Type: pathref.TypeS3, Root: "nope", Path: "a"}); err == nil {
		t.Fatal("internal = nil, want unknown-root error")
	}
}

func TestTypeS3EntryAndInfo(t *testing.T) {
	entry := typeS3Entry(fs.Entry{Path: "/__s3__/mybucket/dir/a.txt", Name: "a.txt"})
	if entry.Path != "dir/a.txt" || entry.RootType != "s3" || entry.Root != "mybucket" {
		t.Errorf("entry = %+v", entry)
	}
	info := typeS3FileInfo(fs.FileInfo{Path: "/__s3__/mybucket"})
	if info.Path != "" || info.RootType != "s3" || info.Root != "mybucket" {
		t.Errorf("info = %+v", info)
	}
	// Local paths pass through untouched.
	local := typeS3Entry(fs.Entry{Path: "/data/a.txt"})
	if local.Path != "/data/a.txt" || local.RootType != "" {
		t.Errorf("local entry mutated: %+v", local)
	}
}
