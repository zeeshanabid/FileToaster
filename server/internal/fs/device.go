package fs

import (
	"os"
	"path/filepath"
	"syscall"
)

// SameDevice reports whether a and b live on the same filesystem.
// It compares the device ID (st_dev) from stat(2) on Unix systems.
// Falls back to assuming different devices on error or non-Unix platforms.
func SameDevice(a, b string) (bool, error) {
	ai, aerr := os.Lstat(a)
	if aerr != nil {
		return false, aerr
	}
	bi, berr := os.Lstat(b)
	if berr != nil {
		return false, berr
	}
	if !ai.IsDir() {
		a = filepath.Dir(a)
	}
	if !bi.IsDir() {
		b = filepath.Dir(b)
	}

	sa, ok := ai.Sys().(*syscall.Stat_t)
	if !ok {
		return false, nil
	}
	sb, ok := bi.Sys().(*syscall.Stat_t)
	if !ok {
		return false, nil
	}
	return sa.Dev == sb.Dev, nil
}
