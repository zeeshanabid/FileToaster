package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/protocol"
	"filetoaster/internal/service"
)

// newCopyEndpointS3 wires the copy endpoint the way serve.go does, with a fake
// S3 root alongside the local allowed root, so typed S3 references route
// through the real handler and task lifecycle.
func newCopyEndpointS3(t *testing.T, root string, fake *apiFakeS3) (http.Handler, *http.Cookie) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.AllowedPaths = []config.AllowedPath{{Name: "Files", Path: root}}
	cfg.S3CompatibleRoots = []config.S3CompatibleRoot{{Name: "mybucket", Bucket: "bucket"}}
	cfg.MaxParallelTasks = 4
	fsCfg := newFSConfig(cfg)
	// Replace the startup-built client set with the fake.
	s3Roots, err := s3fs.NewRootsWithClients(
		cfg.S3CompatibleRoots,
		map[string]s3fs.S3API{"mybucket": fake},
	)
	if err != nil {
		t.Fatal(err)
	}
	fsCfg.S3 = s3Roots
	roots := func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }
	s3roots := func() *s3fs.Roots { return fsCfg.S3 }
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.NewService(cfg.MaxParallelTasks, logger, "test-instance")
	registerCopyOp(svc, roots, s3roots, cfg)
	taskSrv := protocol.NewServer(svc, logger)
	guard := newTestGuard(t)
	return guard.Middleware(http.HandlerFunc(taskSrv.ServeCopy)), signedSession(t, guard)
}

// TestServeCopyS3ToLocalTyped verifies a copy whose source is an S3 typed
// reference and destination local: the handler accepts the typed payload, the
// task streams the object out of the bucket into the local folder.
func TestServeCopyS3ToLocalTyped(t *testing.T) {
	parent := t.TempDir()
	fake := &apiFakeS3{objects: map[string][]byte{"dir/a.txt": []byte("s3-payload")}}
	dstDir := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	handler, cookie := newCopyEndpointS3(t, parent, fake)

	body, _ := json.Marshal(map[string]any{
		"paths": []map[string]any{{"type": "s3", "root": "mybucket", "path": "dir/a.txt"}},
		"dest":  map[string]any{"type": "local", "path": dstDir},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/copy", bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}

	waitFor(t, func() bool {
		data, err := os.ReadFile(filepath.Join(dstDir, "a.txt"))
		return err == nil && string(data) == "s3-payload"
	})
}

// TestServeCopyLocalToS3Typed verifies the reverse direction: a local typed
// source copied into an S3 typed destination lands as a bucket object.
func TestServeCopyLocalToS3Typed(t *testing.T) {
	parent := t.TempDir()
	src := filepath.Join(parent, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("local-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := &apiFakeS3{objects: map[string][]byte{}}
	handler, cookie := newCopyEndpointS3(t, parent, fake)

	body, _ := json.Marshal(map[string]any{
		"paths": []map[string]any{{"type": "local", "path": filepath.Join(src, "a.txt")}},
		"dest":  map[string]any{"type": "s3", "root": "mybucket", "path": "out"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/copy", bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}

	waitFor(t, func() bool {
		return string(fake.objects["out/a.txt"]) == "local-payload"
	})
}

// TestServeCopyTypedUnknownRootRejected verifies an S3 reference naming an
// unconfigured root is rejected at submit time (400), not silently misrouted.
func TestServeCopyTypedUnknownRootRejected(t *testing.T) {
	parent := t.TempDir()
	fake := &apiFakeS3{objects: map[string][]byte{}}
	handler, cookie := newCopyEndpointS3(t, parent, fake)

	body, _ := json.Marshal(map[string]any{
		"paths": []map[string]any{{"type": "s3", "root": "nope", "path": "a.txt"}},
		"dest":  map[string]any{"type": "local", "path": parent},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/copy", bytes.NewReader(body))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusAccepted {
		t.Fatalf("status = 202, want rejection for unknown s3 root")
	}
}
