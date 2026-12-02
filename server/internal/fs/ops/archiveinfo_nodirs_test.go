package ops

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"filetoaster/internal/fs"
)

func TestArchiveInfoNoExplicitDirEntries(t *testing.T) {
	// Create a zip with nested files but NO explicit directory entries
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Add files without directory entries
	w, _ := zw.Create("dir1/file1.txt")
	w.Write([]byte("content1"))

	w, _ = zw.Create("dir1/dir2/file2.txt")
	w.Write([]byte("content2"))

	w, _ = zw.Create("dir1/dir2/dir3/file3.txt")
	w.Write([]byte("content3"))

	zw.Close()

	// Write to temp file
	tmpDir := t.TempDir()
	tmpFile := tmpDir + "/test_nested.zip"
	if err := os.WriteFile(tmpFile, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	roots := fs.NewRoots(tmpDir)
	info, err := ArchiveInfoResolve(roots, tmpFile)
	if err != nil {
		t.Fatalf("ArchiveInfoResolve: %v", err)
	}

	t.Logf("TotalFiles: %d (expected 3)", info.TotalFiles)
	t.Logf("TotalDirs: %d (expected 3: dir1, dir1/dir2, dir1/dir2/dir3)", info.TotalDirs)
	t.Logf("RootFiles: %d (expected 0)", info.RootFiles)
	t.Logf("RootDirs: %d (expected 1: dir1)", info.RootDirs)

	// This is the bug: TotalDirs should be 3 (dir1, dir1/dir2, dir1/dir2/dir3)
	// but the current code only counts explicit directory entries, which is 0
	if info.TotalDirs != 3 {
		t.Errorf("TotalDirs = %d, want 3 (dir1, dir1/dir2, dir1/dir2/dir3)", info.TotalDirs)
	}
}
