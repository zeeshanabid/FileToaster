package ops

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"filetoaster/internal/fs"
)

// makeZip builds a zip archive at dir/archive.zip from the given entries.
// name->"" means a directory entry; name->content means a regular file.
func makeZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range entries {
		if content == "" {
			if _, err := zw.Create(name + "/"); err != nil {
				t.Fatalf("create zip dir: %v", err)
			}
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip file: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip file: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

func makeTarGz(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create targz: %v", err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, content := range entries {
		if content == "" {
			if err := tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
				t.Fatalf("write targz dir header: %v", err)
			}
			continue
		}
		hdr := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write targz file header: %v", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write targz file: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close targz writer: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close targz gzip: %v", err)
	}
}

func TestArchiveInfoZip(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "pkg.zip")
	makeZip(t, archive, map[string]string{
		"readme.txt":    "hello", // root file (5 bytes)
		"notes.log":     "world", // root file (5 bytes)
		"assets":        "",      // root dir
		"assets/a.png":  "abcde", // nested file (5 bytes)
		"assets/sub":    "",      // nested dir (not root-level)
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	if info.ArchiveSize == 0 {
		t.Errorf("ArchiveSize = 0, want > 0")
	}
	if info.EstimatedSize != 15 {
		t.Errorf("EstimatedSize = %d, want 15", info.EstimatedSize)
	}
	if info.TotalFiles != 3 {
		t.Errorf("TotalFiles = %d, want 3", info.TotalFiles)
	}
	if info.TotalDirs != 2 {
		t.Errorf("TotalDirs = %d, want 2", info.TotalDirs)
	}
	if info.RootFiles != 2 {
		t.Errorf("RootFiles = %d, want 2", info.RootFiles)
	}
	if info.RootDirs != 1 {
		t.Errorf("RootDirs = %d, want 1", info.RootDirs)
	}
	// Listing should only contain root-level entries (3): readme.txt, notes.log, assets/
	if len(info.Entries) != 3 {
		t.Fatalf("len(Entries) = %d, want 3", len(info.Entries))
	}
	for _, e := range info.Entries {
		if !e.IsDir && e.Name == "assets/sub" {
			t.Errorf("nested dir %q should not appear in root-level listing", e.Name)
		}
		if e.IsDir && e.Name == "readme.txt" {
			t.Errorf("file %q should not appear as directory in listing", e.Name)
		}
	}
}

func TestArchiveInfoTarGz(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "bundle.tar.gz")
	makeTarGz(t, archive, map[string]string{
		"doc.txt":      "content", // root file (7 bytes)
		"data":         "",        // root dir
		"data/file.bin": "12345678", // nested file (8 bytes)
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	if info.EstimatedSize != 15 {
		t.Errorf("EstimatedSize = %d, want 15", info.EstimatedSize)
	}
	if info.TotalFiles != 2 {
		t.Errorf("TotalFiles = %d, want 2", info.TotalFiles)
	}
	if info.TotalDirs != 1 {
		t.Errorf("TotalDirs = %d, want 1", info.TotalDirs)
	}
	if info.RootFiles != 1 || info.RootDirs != 1 {
		t.Errorf("RootFiles = %d, RootDirs = %d, want 1,1", info.RootFiles, info.RootDirs)
	}
	if len(info.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2", len(info.Entries))
	}
}

func TestArchiveInfoUnsupportedFormat(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "file.rar")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	roots := fs.NewRoots(root)

	if _, err := ArchiveInfoResolve(roots, other); err == nil {
		t.Fatal("expected error for unsupported format, got nil")
	}
}

func TestArchiveInfoDirectoryRejected(t *testing.T) {
	root := t.TempDir()
	roots := fs.NewRoots(root)
	if _, err := ArchiveInfoResolve(roots, root); err == nil {
		t.Fatal("expected error when path is a directory, got nil")
	}
}
