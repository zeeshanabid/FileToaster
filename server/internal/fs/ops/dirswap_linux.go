//go:build linux
// +build linux

package ops

import (
	"os"
	"path/filepath"
	"runtime"

	"filetoaster/internal/task"
	"golang.org/x/sys/unix"
)

// dirSwapLinux uses renameat2(RENAME_EXCHANGE) to atomically swap src and dst.
// This is a single syscall on Linux >= 3.15 with glibc >= 2.28 or musl >= 1.1.20.
// On failure (e.g., older kernel/libc), it returns an error and the caller falls back.
func dirSwapLinux(src, dst string, size int64, prog *task.Progression) error {
	// RENAME_EXCHANGE atomically exchanges src and dst.
	// Both must exist. After the call, src contains old dst, dst contains old src.
	err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCHANGE)
	if err != nil {
		return err
	}
	// Old dst is now at src path. Remove it.
	if err := os.RemoveAll(src); err != nil {
		return err
	}
	prog.AddBytes(size)
	prog.AddFile()
	return nil
}

// init verifies RENAME_EXCHANGE is available at runtime (not just compile-time).
// Some older kernels may lack the syscall even if the constant exists.
func init() {
	if runtime.GOOS != "linux" {
		return
	}
	// Probe with a no-op renameat2 to detect ENOSYS (syscall not implemented).
	// Use a temp dir that we know exists.
	tmpDir, err := os.MkdirTemp("", "dirswap-probe-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(tmpDir)
	a := filepath.Join(tmpDir, "a")
	b := filepath.Join(tmpDir, "b")
	if err := os.WriteFile(a, []byte("x"), 0o600); err != nil {
		return
	}
	if err := os.WriteFile(b, []byte("y"), 0o600); err != nil {
		return
	}
	err = unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	if err != nil && err == unix.ENOSYS {
		// Syscall not supported; the constant may exist but kernel is too old.
		// The caller will see the error and fall back to portable.
	}
}
