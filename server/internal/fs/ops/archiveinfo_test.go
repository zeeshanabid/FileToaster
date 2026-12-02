package ops

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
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
		"readme.txt":   "hello", // root file (5 bytes)
		"notes.log":    "world", // root file (5 bytes)
		"assets":       "",      // root dir
		"assets/a.png": "abcde", // nested file (5 bytes)
		"assets/sub":   "",      // nested dir (not root-level)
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
	if info.Truncated {
		t.Errorf("Truncated = true, want false for small archive")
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
		"doc.txt":       "content",  // root file (7 bytes)
		"data":          "",         // root dir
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
	if info.Truncated {
		t.Errorf("Truncated = true, want false for small archive")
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

func TestArchiveInfoTruncation(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "large.zip")

	// Create entries that exceed the 10k limit
	entries := make(map[string]string, 11000)
	for i := 0; i < 11000; i++ {
		entries[fmt.Sprintf("file%d.txt", i)] = "content"
	}

	f, err := os.Create(archive)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range entries {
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

	roots := fs.NewRoots(root)
	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	if !info.Truncated {
		t.Errorf("Truncated = false, want true for large archive")
	}
	if info.TotalFiles+info.TotalDirs != 10000 {
		t.Errorf("TotalFiles+TotalDirs = %d, want 10000", info.TotalFiles+info.TotalDirs)
	}
}

func TestArchiveInfoOnlyNestedFiles(t *testing.T) {
	// Archive with only nested files under a common prefix (no root-level entries)
	root := t.TempDir()
	archive := filepath.Join(root, "nested.zip")
	makeZip(t, archive, map[string]string{
		"pkg/file1.txt":     "content1",
		"pkg/file2.txt":     "content2",
		"pkg/sub/file3.txt": "content3",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	// Should show implied top-level directory "pkg"
	if info.RootFiles != 0 {
		t.Errorf("RootFiles = %d, want 0", info.RootFiles)
	}
	if info.RootDirs != 1 {
		t.Errorf("RootDirs = %d, want 1", info.RootDirs)
	}
	if info.TotalFiles != 3 {
		t.Errorf("TotalFiles = %d, want 3", info.TotalFiles)
	}
	if len(info.Entries) != 1 {
		t.Fatalf("len(Entries) = %d, want 1", len(info.Entries))
	}
	if info.Entries[0].Name != "pkg" || !info.Entries[0].IsDir {
		t.Errorf("Expected entry 'pkg' as directory, got %q dir=%v", info.Entries[0].Name, info.Entries[0].IsDir)
	}
}

func TestArchiveInfoMixedRootAndNested(t *testing.T) {
	// Archive with both root-level entries and nested content under different prefixes
	root := t.TempDir()
	archive := filepath.Join(root, "mixed.zip")
	makeZip(t, archive, map[string]string{
		"readme.txt":    "root file",
		"config.json":   "config",
		"src/main.go":   "package main",
		"src/utils.go":  "utils",
		"docs/guide.md": "guide",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	// Should have root files + implied directories from nested paths
	if info.RootFiles != 2 {
		t.Errorf("RootFiles = %d, want 2", info.RootFiles)
	}
	// Should have implied directories: src, docs
	if info.RootDirs != 2 {
		t.Errorf("RootDirs = %d, want 2", info.RootDirs)
	}
	if info.TotalFiles != 5 {
		t.Errorf("TotalFiles = %d, want 5", info.TotalFiles)
	}

	// Check entries contain root files and implied dirs
	names := make(map[string]bool)
	for _, e := range info.Entries {
		names[e.Name] = true
	}
	expected := []string{"readme.txt", "config.json", "src", "docs"}
	for _, exp := range expected {
		if !names[exp] {
			t.Errorf("Missing expected entry: %s", exp)
		}
	}
}

func TestArchiveInfoMultipleTopLevelDirs(t *testing.T) {
	// Archive with files under multiple different top-level directories
	root := t.TempDir()
	archive := filepath.Join(root, "multidir.zip")
	makeZip(t, archive, map[string]string{
		"dir1/file1.txt":     "a",
		"dir1/file2.txt":     "b",
		"dir2/file3.txt":     "c",
		"dir3/sub/file4.txt": "d",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	// Should have implied directories for each top-level prefix
	if info.RootFiles != 0 {
		t.Errorf("RootFiles = %d, want 0", info.RootFiles)
	}
	if info.RootDirs != 3 {
		t.Errorf("RootDirs = %d, want 3 (dir1, dir2, dir3)", info.RootDirs)
	}
	if info.TotalFiles != 4 {
		t.Errorf("TotalFiles = %d, want 4", info.TotalFiles)
	}

	names := make(map[string]bool)
	for _, e := range info.Entries {
		names[e.Name] = true
	}
	for _, exp := range []string{"dir1", "dir2", "dir3"} {
		if !names[exp] {
			t.Errorf("Missing expected directory: %s", exp)
		}
	}
}

func TestArchiveInfoExplicitRootDirNotDuplicated(t *testing.T) {
	// Archive with explicit root-level directory AND nested files under same name
	root := t.TempDir()
	archive := filepath.Join(root, "explicit.zip")
	makeZip(t, archive, map[string]string{
		"assets/":              "", // explicit root dir
		"assets/img.png":       "img",
		"assets/css/style.css": "css",
		"other.txt":            "other",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	// Should have root file + explicit root dir (not duplicated)
	if info.RootFiles != 1 {
		t.Errorf("RootFiles = %d, want 1", info.RootFiles)
	}
	if info.RootDirs != 1 {
		t.Errorf("RootDirs = %d, want 1", info.RootDirs)
	}
	if info.TotalFiles != 3 {
		t.Errorf("TotalFiles = %d, want 3", info.TotalFiles)
	}

	names := make(map[string]bool)
	for _, e := range info.Entries {
		names[e.Name] = true
	}
	if !names["assets"] || !names["other.txt"] {
		t.Errorf("Missing expected entries, got: %v", names)
	}
	// Should only have ONE "assets" entry
	assetsCount := 0
	for _, e := range info.Entries {
		if e.Name == "assets" {
			assetsCount++
		}
	}
	if assetsCount != 1 {
		t.Errorf("Expected 1 'assets' entry, got %d", assetsCount)
	}
}

func TestArchiveInfoTarGzSameLogic(t *testing.T) {
	// Verify tar.gz follows same logic as zip
	root := t.TempDir()
	archive := filepath.Join(root, "nested.tar.gz")
	makeTarGz(t, archive, map[string]string{
		"pkg/file1.txt": "content1",
		"pkg/file2.txt": "content2",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	if info.RootFiles != 0 {
		t.Errorf("RootFiles = %d, want 0", info.RootFiles)
	}
	if info.RootDirs != 1 {
		t.Errorf("RootDirs = %d, want 1", info.RootDirs)
	}
	if info.TotalFiles != 2 {
		t.Errorf("TotalFiles = %d, want 2", info.TotalFiles)
	}
	if len(info.Entries) != 1 || info.Entries[0].Name != "pkg" {
		t.Errorf("Expected 'pkg' directory, got %v", info.Entries)
	}
}

func TestArchiveInfoTarSameLogic(t *testing.T) {
	// Verify plain tar follows same logic
	root := t.TempDir()
	archive := filepath.Join(root, "nested.tar")
	makeTar(t, archive, map[string]string{
		"src/main.go": "package main",
		"src/util.go": "util",
	})
	roots := fs.NewRoots(root)

	info, err := ArchiveInfoResolve(roots, archive)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	if info.RootFiles != 0 {
		t.Errorf("RootFiles = %d, want 0", info.RootFiles)
	}
	if info.RootDirs != 1 {
		t.Errorf("RootDirs = %d, want 1", info.RootDirs)
	}
	if info.TotalFiles != 2 {
		t.Errorf("TotalFiles = %d, want 2", info.TotalFiles)
	}
	if len(info.Entries) != 1 || info.Entries[0].Name != "src" {
		t.Errorf("Expected 'src' directory, got %v", info.Entries)
	}
}

// makeTar builds a plain tar archive
func makeTar(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create tar: %v", err)
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for name, content := range entries {
		if content == "" {
			if err := tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
				t.Fatalf("write tar dir header: %v", err)
			}
			continue
		}
		hdr := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar file header: %v", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar file: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
}
