package fs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSameDevice(t *testing.T) {
	parent := t.TempDir()
	a := filepath.Join(parent, "a")
	b := filepath.Join(parent, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	same, err := SameDevice(a, b)
	if err != nil {
		t.Fatalf("SameDevice: %v", err)
	}
	if !same {
		t.Errorf("SameDevice(%q, %q) = false, want true (same temp dir)", a, b)
	}
	if _, err := SameDevice(filepath.Join(parent, "missing"), parent); err == nil {
		t.Errorf("SameDevice(missing) = nil, want error")
	}
}

func TestSameDeviceFilePaths(t *testing.T) {
	parent := t.TempDir()
	a := filepath.Join(parent, "a.txt")
	b := filepath.Join(parent, "b.txt")
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	same, err := SameDevice(a, b)
	if err != nil {
		t.Fatalf("SameDevice: %v", err)
	}
	if !same {
		t.Errorf("SameDevice(%q, %q) = false, want true (same temp dir)", a, b)
	}
}
