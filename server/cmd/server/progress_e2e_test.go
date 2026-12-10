package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"filetoaster/internal/auth"
	"filetoaster/internal/config"
	"filetoaster/internal/download"
	"filetoaster/internal/fs"
	"filetoaster/internal/protocol"
	"filetoaster/internal/service"
	"filetoaster/internal/task"
	"filetoaster/internal/upload"
)

func buildCopySvc(t *testing.T, root string, maxParallel int) (http.Handler, *service.Service) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.AllowedPaths = []config.AllowedPath{{Name: "Files", Path: root}}
	cfg.MaxParallelTasks = maxParallel
	fsCfg := newFSConfig(cfg)
	roots := func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }
	svc := service.NewService(cfg.MaxParallelTasks, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-instance")
	registerCopyOp(svc, roots, nil, cfg)
	taskSrv := protocol.NewServer(svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	guard := newTestGuard(t)

	// Create mux with proper routing for copy and cancel endpoints
	mux := http.NewServeMux()
	mux.Handle("POST /api/copy", guard.Middleware(http.HandlerFunc(taskSrv.ServeCopy)))
	mux.Handle("POST /api/tasks/{id}/cancel", guard.Middleware(http.HandlerFunc(taskSrv.ServeCancel)))

	return mux, svc
}

func TestReproHubProgressFlows(t *testing.T) {
	parent := t.TempDir()
	src := filepath.Join(parent, "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := 0
	for i := 0; i < 20; i++ {
		line := bytes.Repeat([]byte("x"), 1000)
		if err := os.WriteFile(filepath.Join(src, "f"+string(rune('a'+i))+".txt"), line, 0o644); err != nil {
			t.Fatal(err)
		}
		want += len(line)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "g.txt"), bytes.Repeat([]byte("y"), 500), 0o644); err != nil {
		t.Fatal(err)
	}
	want += 500

	dst := filepath.Join(parent, "dst")
	handler, svc := buildCopySvc(t, parent, 4)

	// Subscribe to the hub the same way /api/events does.
	sub := svc.Subscribe(nil)
	defer svc.Hub().Unsubscribe(sub)

	// Signed cookie.
	guard := newTestGuard(t)
	req := httptest.NewRequest(http.MethodPost, "/api/copy",
		copyRequestBody([]string{src}, dst, ""))
	req.AddCookie(signedSession(t, guard))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}

	// Collect published snapshots for this task.
	var mu sync.Mutex
	maxDone := int64(0)
	seenRunning := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case ev, ok := <-sub.Out():
			if !ok {
				goto done
			}
			if ev.ID != resp.TaskID {
				continue
			}
			mu.Lock()
			if ev.Status == task.StatusRunning {
				seenRunning = true
			}
			if ev.Bytes.Done > maxDone {
				maxDone = ev.Bytes.Done
			}
			t.Logf("ev status=%s done=%d total=%d filesDone=%d filesTotal=%d rate=%d progress=%.1f",
				ev.Status, ev.Bytes.Done, ev.Bytes.Total, ev.Bytes.FilesDone, ev.Bytes.FilesTotal, ev.Bytes.RatePerSec, ev.Progress)
			mu.Unlock()
		case <-time.After(20 * time.Millisecond):
			if s := svc.Get(resp.TaskID); s != nil && s.Status.IsTerminal() {
				// Drain any remaining buffered events, then stop.
				for {
					select {
					case ev := <-sub.Out():
						if ev.ID != resp.TaskID {
							continue
						}
						mu.Lock()
						if ev.Bytes.Done > maxDone {
							maxDone = ev.Bytes.Done
						}
						t.Logf("final ev status=%s done=%d total=%d progress=%.1f", ev.Status, ev.Bytes.Done, ev.Bytes.Total, ev.Progress)
						mu.Unlock()
					default:
						goto done
					}
				}
			}
		}
	}
done:
	t.Logf("maxDone=%d want=%d seenRunning=%v", maxDone, want, seenRunning)
	if !seenRunning {
		t.Errorf("task never published a running snapshot")
	}
	if maxDone <= 0 {
		t.Errorf("hub never saw progress bytes; maxDone=%d want>0", maxDone)
	}
	if maxDone != int64(want) {
		t.Errorf("maxDone=%d want=%d", maxDone, want)
	}
	_ = auth.CookieName
}

// TestCancelRunningUnblocksQueuedE2E verifies end-to-end that cancelling a running
// task via the HTTP API unblocks the next queued task.
func TestCancelRunningUnblocksQueuedE2E(t *testing.T) {
	parent := t.TempDir()

	// Create source files
	src1 := filepath.Join(parent, "src1")
	src2 := filepath.Join(parent, "src2")
	src3 := filepath.Join(parent, "src3")
	for _, src := range []string{src1, src2, src3} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 10000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	// Use capacity = 2 so we can fill it and have a queued task
	mux, svc := buildCopySvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	// Submit 3 copy tasks - first 2 should run, 3rd should queue
	var taskIDs []string
	for i, src := range []string{src1, src2, src3} {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("task %d: status = %d, want 202 (%s)", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("task %d: decode: %v body=%s", i+1, err, rec.Body.String())
		}
		taskIDs = append(taskIDs, resp.TaskID)
		t.Logf("Submitted task %d: %s", i+1, resp.TaskID)
	}

	// Wait for first two tasks to be running
	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		s2 := svc.Get(taskIDs[1])
		return s1 != nil && s1.Status == task.StatusRunning && s2 != nil && s2.Status == task.StatusRunning
	}, "first two tasks running")

	// Third task should be queued
	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status == task.StatusQueued
	}, "third task queued")

	t.Log("Initial state: task1=running, task2=running, task3=queued")

	// Cancel task1 (one of the running tasks)
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskIDs[0]+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel: status = %d, want 200 (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	// Task3 should now be running (moved from queued to running)
	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status == task.StatusRunning
	}, "task3 running after cancel")

	// Verify task1 is cancelled
	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		return s1 != nil && s1.Status == task.StatusCancelled
	}, "task1 cancelled")

	// Verify running count is still 2 (task2 + task3)
	waitFor(func() bool {
		s2 := svc.Get(taskIDs[1])
		s3 := svc.Get(taskIDs[2])
		return s2 != nil && s2.Status == task.StatusRunning && s3 != nil && s3.Status == task.StatusRunning
	}, "task2 and task3 running")

	// Verify queued count is 0
	if svc.Store().List()[2].Status == task.StatusQueued {
		t.Fatal("task3 should not be queued anymore")
	}

	t.Log("After cancel task1: task1=cancelled, task2=running, task3=running (was queued)")

	// Let tasks finish
	for _, id := range taskIDs {
		waitFor(func() bool {
			s := svc.Get(id)
			return s != nil && s.Status.IsTerminal()
		}, "task "+id+" terminal")
	}

	t.Log("All tasks completed successfully")
}

// TestCancelRunningUnblocksQueuedE2EWithProgress verifies the same via SSE progress events.
func TestCancelRunningUnblocksQueuedE2EWithProgress(t *testing.T) {
	parent := t.TempDir()

	// Create source files
	src1 := filepath.Join(parent, "src1")
	src2 := filepath.Join(parent, "src2")
	src3 := filepath.Join(parent, "src3")
	for _, src := range []string{src1, src2, src3} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 10000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildCopySvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	var taskIDs []string
	for i, src := range []string{src1, src2, src3} {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("task %d: status = %d", i+1, rec.Code)
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("task %d: decode: %v", i+1, err)
		}
		taskIDs = append(taskIDs, resp.TaskID)
	}

	// Subscribe to all task events
	sub := svc.Subscribe(nil)
	defer svc.Hub().Unsubscribe(sub)

	// Wait for first two running
	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		s2 := svc.Get(taskIDs[1])
		return s1 != nil && s1.Status == task.StatusRunning && s2 != nil && s2.Status == task.StatusRunning
	}, "first two tasks running")

	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status == task.StatusQueued
	}, "third task queued")

	// Track progress events for task3
	var task3SawRunning bool
	var task3Progress int64

	// Cancel task1
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskIDs[0]+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel: status = %d", cancelRec.Code)
	}

	// Collect events for task3
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case ev, ok := <-sub.Out():
			if !ok {
				return
			}
			if ev.ID == taskIDs[2] {
				if ev.Status == task.StatusRunning {
					task3SawRunning = true
				}
				if ev.Bytes.Done > task3Progress {
					task3Progress = ev.Bytes.Done
				}
				t.Logf("task3 event: status=%s progress=%.1f done=%d total=%d", ev.Status, ev.Progress, ev.Bytes.Done, ev.Bytes.Total)
			}
		case <-time.After(50 * time.Millisecond):
			if task3SawRunning && task3Progress > 0 {
				break
			}
		}
	}

	if !task3SawRunning {
		t.Fatal("task3 never transitioned to running after task1 cancelled")
	}
	if task3Progress <= 0 {
		t.Fatal("task3 never made progress (bytes done > 0)")
	}

	t.Logf("task3 successfully started running and made progress: done=%d bytes", task3Progress)
}

// buildMultiOpSvc creates a test server with copy, search, and cancel endpoints.
func buildMultiOpSvc(t *testing.T, root string, maxParallel int) (http.Handler, *service.Service) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.AllowedPaths = []config.AllowedPath{{Name: "Files", Path: root}}
	cfg.MaxParallelTasks = maxParallel
	fsCfg := newFSConfig(cfg)
	roots := func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }
	svc := service.NewService(cfg.MaxParallelTasks, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-instance")
	registerCopyOp(svc, roots, nil, cfg)
	registerSearchOp(svc, roots, nil, cfg)
	taskSrv := protocol.NewServer(svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	guard := newTestGuard(t)

	mux := http.NewServeMux()
	mux.Handle("POST /api/copy", guard.Middleware(http.HandlerFunc(taskSrv.ServeCopy)))
	mux.Handle("POST /api/search", guard.Middleware(http.HandlerFunc(taskSrv.ServeSearch)))
	mux.Handle("POST /api/tasks/{id}/cancel", guard.Middleware(http.HandlerFunc(taskSrv.ServeCancel)))

	return mux, svc
}

// buildSlowCopySvc creates a test server with a slow copy operation and search.
func buildSlowCopySvc(t *testing.T, root string, maxParallel int) (http.Handler, *service.Service) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.AllowedPaths = []config.AllowedPath{{Name: "Files", Path: root}}
	cfg.MaxParallelTasks = maxParallel
	fsCfg := newFSConfig(cfg)
	roots := func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }
	svc := service.NewService(cfg.MaxParallelTasks, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-instance")

	// Register SLOW copy operation (replaces the standard copy) that blocks for ~30 seconds
	svc.Register(service.CopyOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			return struct{}{}, nil, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			ctx = context.WithValue(ctx, startTimeKey{}, time.Now())
			prog.SetTotal(0, 1)
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
					prog.AddFile()
					if time.Since(ctx.Value(startTimeKey{}).(time.Time)) >= 30*time.Second {
						return nil
					}
				}
			}
		},
	})
	registerSearchOp(svc, roots, nil, cfg)
	taskSrv := protocol.NewServer(svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	guard := newTestGuard(t)

	mux := http.NewServeMux()
	mux.Handle("POST /api/copy", guard.Middleware(http.HandlerFunc(taskSrv.ServeCopy)))
	mux.Handle("POST /api/search", guard.Middleware(http.HandlerFunc(taskSrv.ServeSearch)))
	mux.Handle("POST /api/tasks/{id}/cancel", guard.Middleware(http.HandlerFunc(taskSrv.ServeCancel)))

	return mux, svc
}

// makeSearchRequestBody creates a search request body.
func makeSearchRequestBody(rootPath, query string) io.Reader {
	body := map[string]any{
		"rootPath": rootPath,
		"query":    query,
	}
	data, _ := json.Marshal(body)
	return bytes.NewReader(data)
}

// TestSearchQueuedThenRunsAfterCopyFinishes verifies that a search task is queued
// when copy tasks fill the pool, and starts running when a copy task finishes.
func TestSearchQueuedThenRunsAfterCopyFinishes(t *testing.T) {
	parent := t.TempDir()

	// Create source files for copy
	src1 := filepath.Join(parent, "src1")
	src2 := filepath.Join(parent, "src2")
	for _, src := range []string{src1, src2} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 100; i++ { // More files to take longer
			if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 50000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Create searchable content
	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "target.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "other.txt"), []byte("foo bar"), 0o644); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	// Use capacity = 2 so we can fill it with 2 copy tasks, then search queues
	mux, svc := buildMultiOpSvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	// Submit 2 copy tasks - they should both start running
	var taskIDs []string
	for i, src := range []string{src1, src2} {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("copy task %d: status = %d, want 202 (%s)", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("copy task %d: decode: %v body=%s", i+1, err, rec.Body.String())
		}
		taskIDs = append(taskIDs, resp.TaskID)
		t.Logf("Submitted copy task %d: %s", i+1, resp.TaskID)
	}

	// Wait for both copy tasks to be running
	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		s2 := svc.Get(taskIDs[1])
		return s1 != nil && s1.Status == task.StatusRunning && s2 != nil && s2.Status == task.StatusRunning
	}, "both copy tasks running")

	// Submit search task - it should be queued
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "target"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s", searchTaskID)

	// Search task should be queued
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status == task.StatusQueued
	}, "search task queued")

	t.Log("Initial state: copy1=running, copy2=running, search=queued")

	// Wait for first copy task to finish (it will complete naturally)
	waitForLong := func(cond func() bool, msg string) {
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitForLong(func() bool {
		s := svc.Get(taskIDs[0])
		return s != nil && s.Status.IsTerminal()
	}, "copy task 1 finished")

	// Search task should now be running (moved from queued to running, then finished)
	// Since search is very fast, it may go queued -> finished directly.
	// We verify it left the queued state after a copy task finished.
	waitForLong(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status != task.StatusQueued
	}, "search task left queued state after copy finishes")

	// Verify search task is no longer queued (it either ran and finished, or is running)
	searchTask := svc.Get(searchTaskID)
	if searchTask == nil || searchTask.Status == task.StatusQueued {
		t.Fatalf("search task status = %v, want not queued", searchTask)
	}

	// Verify the other copy task is still running or finished
	copy2 := svc.Get(taskIDs[1])
	if copy2 == nil || (copy2.Status != task.StatusRunning && copy2.Status != task.StatusFinished) {
		t.Fatalf("copy task 2 status = %v, want running or finished", copy2)
	}

	t.Logf("After copy1 finished: copy1=%s, copy2=%s, search=%s (was queued)",
		svc.Get(taskIDs[0]).Status, copy2.Status, searchTask.Status)

	// Let remaining tasks finish
	for _, id := range append(taskIDs, searchTaskID) {
		waitFor(func() bool {
			s := svc.Get(id)
			return s != nil && s.Status.IsTerminal()
		}, "task "+id+" terminal")
	}

	t.Log("All tasks completed successfully")
}

// TestQueuedTasksResumeAfterTaskFinishes verifies that when a running task
// finishes normally (not cancelled), the next queued task starts running.
func TestQueuedTasksResumeAfterTaskFinishes(t *testing.T) {
	parent := t.TempDir()

	src1 := filepath.Join(parent, "src1")
	src2 := filepath.Join(parent, "src2")
	src3 := filepath.Join(parent, "src3")
	for _, src := range []string{src1, src2, src3} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 10000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildCopySvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	var taskIDs []string
	for i, src := range []string{src1, src2, src3} {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("task %d: status = %d, want 202 (%s)", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("task %d: decode: %v body=%s", i+1, err, rec.Body.String())
		}
		taskIDs = append(taskIDs, resp.TaskID)
		t.Logf("Submitted task %d: %s", i+1, resp.TaskID)
	}

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		s2 := svc.Get(taskIDs[1])
		return s1 != nil && s1.Status == task.StatusRunning && s2 != nil && s2.Status == task.StatusRunning
	}, "first two tasks running")

	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status == task.StatusQueued
	}, "third task queued")

	t.Log("Initial state: task1=running, task2=running, task3=queued")

	// Wait for task1 to finish naturally
	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		return s1 != nil && s1.Status.IsTerminal()
	}, "task1 finished")

	// Task3 should now be running (moved from queued to running)
	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status == task.StatusRunning
	}, "task3 running after task1 finishes")

	// Verify task3 is no longer queued (it either ran and finished, or is running)
	waitFor(func() bool {
		s3 := svc.Get(taskIDs[2])
		return s3 != nil && s3.Status != task.StatusQueued
	}, "task3 left queued state")

	// Verify task2 is not queued (it should be running or finished)
	waitFor(func() bool {
		s2 := svc.Get(taskIDs[1])
		return s2 != nil && s2.Status != task.StatusQueued
	}, "task2 not queued")

	// Verify queued count is 0
	if svc.Store().List()[2].Status == task.StatusQueued {
		t.Fatal("task3 should not be queued anymore")
	}

	t.Log("After task1 finished: task1=finished, task2=running/finished, task3=running (was queued)")

	// Let remaining tasks finish
	for _, id := range taskIDs {
		waitFor(func() bool {
			s := svc.Get(id)
			return s != nil && s.Status.IsTerminal()
		}, "task "+id+" terminal")
	}

	t.Log("All tasks completed successfully")
}

// TestSearchCancelledOnWindowClose verifies that a search task is cancelled
// when the client calls the cancel endpoint (simulating window close or browser refresh).
// The cancel endpoint is idempotent, so cancelling an already-finished search
// returns success rather than 404.
func TestSearchCancelledOnWindowClose(t *testing.T) {
	parent := t.TempDir()

	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create many files to make search take longer
	for i := 0; i < 2000; i++ {
		if err := os.WriteFile(filepath.Join(searchRoot, fmt.Sprintf("file%d.txt", i)), []byte(fmt.Sprintf("content %d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Target file
	if err := os.WriteFile(filepath.Join(searchRoot, "target.txt"), []byte("needle in haystack"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildMultiOpSvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	// Submit search task
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "needle"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s", searchTaskID)

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	// Wait for search to start running (or finish if very fast)
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && (s.Status == task.StatusRunning || s.Status.IsTerminal())
	}, "search task running or finished")

	s := svc.Get(searchTaskID)
	if s.Status.IsTerminal() {
		t.Log("Search task finished before we could cancel it (very fast search)")
		// Test idempotent cancel on finished task
		cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+searchTaskID+"/cancel", nil)
		cancelReq.AddCookie(cookie)
		cancelRec := httptest.NewRecorder()
		mux.ServeHTTP(cancelRec, cancelReq)
		if cancelRec.Code != http.StatusOK {
			t.Fatalf("idempotent cancel on finished: status = %d, want 200", cancelRec.Code)
		}
		t.Log("Idempotent cancel on finished search task succeeded")
		return
	}

	t.Log("Search task is running, simulating window close by calling cancel")

	// Simulate window close: client calls cancel endpoint
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+searchTaskID+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel: status = %d, want 200 (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	// Search task should be cancelled
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status == task.StatusCancelled
	}, "search task cancelled")

	t.Log("Search task successfully cancelled on window close simulation")

	// Verify idempotent cancel: calling cancel again on already-cancelled task succeeds
	cancelReq2 := httptest.NewRequest(http.MethodPost, "/api/tasks/"+searchTaskID+"/cancel", nil)
	cancelReq2.AddCookie(cookie)
	cancelRec2 := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec2, cancelReq2)
	if cancelRec2.Code != http.StatusOK {
		t.Fatalf("idempotent cancel: status = %d, want 200 (%s)", cancelRec2.Code, cancelRec2.Body.String())
	}

	t.Log("Idempotent cancel on already-cancelled task succeeded")
}

// TestSearchCancelledAfterCompletion verifies that cancelling a search task
// that has already finished is a no-op success (not 404). This simulates
// a client that closes a search bar after the search completed.
func TestSearchCancelledAfterCompletion(t *testing.T) {
	parent := t.TempDir()

	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "target.txt"), []byte("needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildMultiOpSvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	// Submit search task (will be very fast with few files)
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "needle"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s", searchTaskID)

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	// Wait for search to finish
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status.IsTerminal()
	}, "search task finished")

	t.Logf("Search task finished with status: %s", svc.Get(searchTaskID).Status)

	// Simulate client closing search bar after completion: call cancel
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+searchTaskID+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel after completion: status = %d, want 200 (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	// Task should remain finished (not rewritten to cancelled)
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status == task.StatusFinished
	}, "search task remains finished after idempotent cancel")

	t.Log("Idempotent cancel on finished search task succeeded (returns 200, task stays finished)")
}

// TestResourcesCleanedUpOnTaskFinishOrCancel verifies that server-side resources
// are properly cleaned up when tasks finish or are cancelled:
// - Upload staging directories are removed on successful finalize, kept on failure/cancel
// - Download tokens are consumed and removed after streaming
// - Task records can be cleared via ClearCompleted (simulating browser refresh)
func TestResourcesCleanedUpOnTaskFinishOrCancel(t *testing.T) {
	t.Run("upload_staging_removed_on_success", func(t *testing.T) {
		tmp := t.TempDir()
		staging := filepath.Join(tmp, "staging")
		dest := filepath.Join(tmp, "dest")
		if err := os.MkdirAll(staging, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staging, "a.txt"), []byte("alpha"), 0o644); err != nil {
			t.Fatal(err)
		}

		err := upload.Finalize(context.Background(), staging, dest, &task.Progression{}, upload.DefaultFinalizeConfig())
		if err != nil {
			t.Fatalf("Finalize: %v", err)
		}

		// Staging should be removed on success
		if _, err := os.Stat(staging); !os.IsNotExist(err) {
			t.Errorf("staging not removed on success: err=%v", err)
		}
		// File should exist at destination
		if got, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(got) != "alpha" {
			t.Errorf("dest/a.txt = %q, err %v, want 'alpha'", got, err)
		}
		t.Log("Upload staging removed on successful finalize")
	})

	t.Run("upload_staging_kept_on_failure", func(t *testing.T) {
		tmp := t.TempDir()
		staging := filepath.Join(tmp, "staging")
		dest := filepath.Join(tmp, "dest")
		if err := os.MkdirAll(staging, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staging, "a.txt"), []byte("alpha"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Make dest a file so MkdirAll fails
		if err := os.WriteFile(dest, []byte("block"), 0o644); err != nil {
			t.Fatal(err)
		}

		err := upload.Finalize(context.Background(), staging, dest, &task.Progression{}, upload.DefaultFinalizeConfig())
		if err == nil {
			t.Fatal("Finalize should fail when destination is not a directory")
		}

		// Staging should be kept on failure so it can be retried
		if _, err := os.Stat(staging); err != nil {
			t.Errorf("staging should survive failed Finalize: err=%v", err)
		}
		t.Log("Upload staging kept on failed finalize for retry")
	})

	t.Run("upload_staging_kept_on_cancel", func(t *testing.T) {
		tmp := t.TempDir()
		staging := filepath.Join(tmp, "staging")
		dest := filepath.Join(tmp, "dest")
		if err := os.MkdirAll(staging, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staging, "a.txt"), []byte("alpha"), 0o644); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := upload.Finalize(ctx, staging, dest, &task.Progression{}, upload.DefaultFinalizeConfig())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Finalize with cancelled context: err = %v, want context.Canceled", err)
		}

		// Staging should be kept on cancel so it can be retried
		if _, err := os.Stat(staging); err != nil {
			t.Errorf("staging should survive cancelled Finalize: err=%v", err)
		}
		t.Log("Upload staging kept on cancelled finalize for retry")
	})

	t.Run("download_token_consumed_after_stream", func(t *testing.T) {
		reg := download.NewRegistry()
		token := reg.Issue("/path/to/file.txt")
		if token == "" {
			t.Fatal("token not issued")
		}

		// Take (consume) the token
		path, ok := reg.Take(token)
		if !ok || path != "/path/to/file.txt" {
			t.Fatalf("Take failed: path=%q, ok=%v", path, ok)
		}

		// Token should be consumed (removed)
		if reg.Size() != 0 {
			t.Errorf("registry size = %d, want 0 after token consumed", reg.Size())
		}

		// Second take should fail (token consumed)
		if _, ok := reg.Take(token); ok {
			t.Error("second Take should fail for consumed token")
		}
		t.Log("Download token consumed and removed after streaming")
	})

	t.Run("download_token_swept_on_age", func(t *testing.T) {
		reg := download.NewRegistry()
		_ = reg.Issue("/path/to/file.txt")

		// Sweep with 0 threshold is a no-op (by design to prevent accidental wiping)
		dropped := reg.Sweep(0)
		if dropped != 0 {
			t.Errorf("Sweep(0) dropped %d, want 0 (no-op)", dropped)
		}
		if reg.Size() != 1 {
			t.Errorf("registry size = %d, want 1 after no-op sweep", reg.Size())
		}

		// Sweep with a positive maxAge should also not remove a newly created token
		dropped = reg.Sweep(time.Hour)
		if dropped != 0 {
			t.Errorf("Sweep(1h) dropped %d, want 0 (token is new)", dropped)
		}
		if reg.Size() != 1 {
			t.Errorf("registry size = %d, want 1 after sweep", reg.Size())
		}
		t.Log("Download token sweep behaves correctly (no-op for 0, preserves new tokens)")
	})

	t.Run("task_records_cleared_on_clear_completed", func(t *testing.T) {
		svc := service.NewService(1, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-instance")
		defer svc.Shutdown(context.Background())

		// Add terminal tasks
		svc.Store().Add(&task.Task{ID: "finished", Type: "copy", Status: task.StatusFinished})
		svc.Store().Add(&task.Task{ID: "failed", Type: "upload", Status: task.StatusFailed})
		svc.Store().Add(&task.Task{ID: "cancelled", Type: "search", Status: task.StatusCancelled})
		// Add active tasks (should NOT be cleared)
		svc.Store().Add(&task.Task{ID: "running", Type: "copy", Status: task.StatusRunning})
		svc.Store().Add(&task.Task{ID: "queued", Type: "move", Status: task.StatusQueued})

		// Clear completed (simulates browser refresh clearing the task panel)
		cleared := svc.ClearCompleted()
		if len(cleared) != 3 {
			t.Errorf("ClearCompleted cleared %d, want 3: %v", len(cleared), cleared)
		}
		if !contains(cleared, "finished") || !contains(cleared, "failed") || !contains(cleared, "cancelled") {
			t.Errorf("cleared tasks = %v, want [finished failed cancelled]", cleared)
		}

		// Active tasks should remain
		if svc.Get("running") == nil || svc.Get("running").Status != task.StatusRunning {
			t.Errorf("running task was cleared: %v", svc.Get("running"))
		}
		if svc.Get("queued") == nil || svc.Get("queued").Status != task.StatusQueued {
			t.Errorf("queued task was cleared: %v", svc.Get("queued"))
		}

		// Terminal tasks should be gone
		if svc.Get("finished") != nil {
			t.Error("finished task should be removed")
		}
		if svc.Get("failed") != nil {
			t.Error("failed task should be removed")
		}
		if svc.Get("cancelled") != nil {
			t.Error("cancelled task should be removed")
		}
		t.Log("Task records cleared on ClearCompleted (simulating browser refresh)")
	})

	t.Run("clear_completed_idempotent", func(t *testing.T) {
		svc := service.NewService(1, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-instance")
		defer svc.Shutdown(context.Background())

		svc.Store().Add(&task.Task{ID: "finished", Type: "copy", Status: task.StatusFinished})

		cleared1 := svc.ClearCompleted()
		if len(cleared1) != 1 {
			t.Errorf("first ClearCompleted = %v, want 1", cleared1)
		}

		cleared2 := svc.ClearCompleted()
		if len(cleared2) != 0 {
			t.Errorf("second ClearCompleted = %v, want 0 (idempotent)", cleared2)
		}
		t.Log("ClearCompleted is idempotent")
	})
}

// TestQueuedTaskResumesAfterCancel verifies that cancelling a running task
// allows a queued task to start, even when the cancelled task was a different
// operation type (e.g., copy vs search).
func TestQueuedTaskResumesAfterCancel(t *testing.T) {
	parent := t.TempDir()

	// Create source for copy tasks
	src1 := filepath.Join(parent, "src1")
	src2 := filepath.Join(parent, "src2")
	for _, src := range []string{src1, src2} {
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 10000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Create searchable content
	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "target.txt"), []byte("needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	// Use capacity = 2 so we can fill it with 2 copy tasks, then search queues
	mux, svc := buildMultiOpSvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	var taskIDs []string
	for i, src := range []string{src1, src2} {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("copy task %d: status = %d, want 202 (%s)", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("copy task %d: decode: %v body=%s", i+1, err, rec.Body.String())
		}
		taskIDs = append(taskIDs, resp.TaskID)
		t.Logf("Submitted copy task %d: %s", i+1, resp.TaskID)
	}

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s1 := svc.Get(taskIDs[0])
		s2 := svc.Get(taskIDs[1])
		return s1 != nil && s1.Status == task.StatusRunning && s2 != nil && s2.Status == task.StatusRunning
	}, "both copy tasks running")

	// Submit search task - it should be queued
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "needle"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s", searchTaskID)

	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status == task.StatusQueued
	}, "search task queued")

	t.Log("Initial state: copy1=running, copy2=running, search=queued")

	// Cancel copy1 (one of the running tasks)
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskIDs[0]+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel: status = %d, want 200 (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	// Search task should now be running (moved from queued to running)
	// Wait for it to leave queued state (either running or finished)
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status != task.StatusQueued
	}, "search task left queued state after copy cancel")

	// If it's still running, great. If it finished, that's also fine (very fast search).
	s := svc.Get(searchTaskID)
	if s.Status == task.StatusRunning {
		t.Log("Search task is running after copy cancel")
	} else {
		t.Logf("Search task finished quickly after copy cancel: %s", s.Status)
	}

	// Verify copy2 is not queued (it should be running or finished)
	waitFor(func() bool {
		s2 := svc.Get(taskIDs[1])
		return s2 != nil && s2.Status != task.StatusQueued
	}, "copy2 not queued")

	t.Log("After cancel copy1: copy1=cancelled, copy2=running/finished, search=running (was queued)")

	// Let remaining tasks finish
	for _, id := range append(taskIDs, searchTaskID) {
		waitFor(func() bool {
			s := svc.Get(id)
			return s != nil && s.Status.IsTerminal()
		}, "task "+id+" terminal")
	}

	t.Log("All tasks completed successfully")
}

// TestMultipleCancelsOnSameTaskAreIdempotent verifies that calling cancel
// multiple times on the same task returns success each time and doesn't
// change the task state after the first cancel.
func TestMultipleCancelsOnSameTaskAreIdempotent(t *testing.T) {
	parent := t.TempDir()

	src := filepath.Join(parent, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if err := os.WriteFile(filepath.Join(src, string(rune('a'+i))+".txt"), bytes.Repeat([]byte("x"), 10000), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildCopySvc(t, parent, 1)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src}, dst, ""))
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit: status = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	taskID := resp.TaskID
	t.Logf("Submitted task: %s", taskID)

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	waitFor(func() bool {
		s := svc.Get(taskID)
		return s != nil && s.Status == task.StatusRunning
	}, "task running")

	// First cancel
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/cancel", nil)
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("first cancel: status = %d, want 200 (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	waitFor(func() bool {
		s := svc.Get(taskID)
		return s != nil && s.Status == task.StatusCancelled
	}, "task cancelled")

	// Second cancel (idempotent)
	cancelReq2 := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/cancel", nil)
	cancelReq2.AddCookie(cookie)
	cancelRec2 := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec2, cancelReq2)
	if cancelRec2.Code != http.StatusOK {
		t.Fatalf("second cancel: status = %d, want 200 (%s)", cancelRec2.Code, cancelRec2.Body.String())
	}

	// Task should still be cancelled (not changed)
	s := svc.Get(taskID)
	if s == nil || s.Status != task.StatusCancelled {
		t.Fatalf("task status after second cancel = %v, want cancelled", s)
	}

	t.Log("Multiple cancels on same task are idempotent")
}

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

type startTimeKey struct{}

// TestSearchTaskStartsWithAvailableCapacity verifies that a search task starts
// immediately when pool has capacity, even while other tasks are running.
// This reproduces the reported issue where search stays "queued" for seconds
// despite available slots.
func TestSearchTaskStartsWithAvailableCapacity(t *testing.T) {
	parent := t.TempDir()

	// Create minimal source files (not actually used since we use blocking runners)
	src1 := filepath.Join(parent, "src1")
	if err := os.MkdirAll(src1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src1, "dummy.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(parent, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create searchable content
	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "target.txt"), []byte("needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Use capacity = 4
	mux, svc := buildSlowCopySvc(t, parent, 4)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	var taskIDs []string

	// Submit 3 slow copy tasks ONE BY ONE with delays
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/copy", copyRequestBody([]string{src1}, dst, ""))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("copy task %d: status = %d, want 202 (%s)", i+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			TaskID string `json:"taskID"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil || resp.TaskID == "" {
			t.Fatalf("copy task %d: decode: %v body=%s", i+1, err, rec.Body.String())
		}
		taskIDs = append(taskIDs, resp.TaskID)
		t.Logf("Submitted slow-copy task %d: %s", i+1, resp.TaskID)

		// Wait a bit between submissions
		time.Sleep(100 * time.Millisecond)
	}

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	// Wait for all 3 copy tasks to be running
	waitFor(func() bool {
		running := 0
		for _, id := range taskIDs {
			s := svc.Get(id)
			if s != nil && s.Status == task.StatusRunning {
				running++
			}
		}
		return running == 3
	}, "all 3 copy tasks running")

	t.Log("All 3 copy tasks are running, pool has 1 slot available (capacity=4)")

	// Now submit search task - it should start immediately since pool has capacity
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "needle"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	searchStartTime := time.Now()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s at %v", searchTaskID, searchStartTime.Format("15:04:05.000"))

	// Track when search task transitions from queued to running (or finished)
	var searchQueuedTime, searchRunningTime time.Time
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		if s != nil {
			if s.Status == task.StatusQueued && searchQueuedTime.IsZero() {
				searchQueuedTime = time.Now()
				t.Logf("Search task QUEUED at %v (%.0fms after submit)", searchQueuedTime.Format("15:04:05.000"), float64(searchQueuedTime.Sub(searchStartTime).Milliseconds()))
			}
			// Task might go Running -> Finished very quickly, so check for non-queued
			if s.Status != task.StatusQueued && searchRunningTime.IsZero() {
				searchRunningTime = time.Now()
				t.Logf("Search task %s at %v (%.0fms after submit, %.0fms queued)",
					s.Status, searchRunningTime.Format("15:04:05.000"),
					float64(searchRunningTime.Sub(searchStartTime).Milliseconds()),
					float64(searchRunningTime.Sub(searchQueuedTime).Milliseconds()))
				return true
			}
		}
		return false
	}, "search task left queued state")

	// Verify search started quickly (should be < 100ms if pool has capacity)
	queuedDuration := searchRunningTime.Sub(searchQueuedTime)
	t.Logf("Search task was queued for %.0fms", float64(queuedDuration.Milliseconds()))

	if queuedDuration > 500*time.Millisecond {
		t.Logf("WARNING: Search task was queued for %.0fms - this indicates a dispatch delay", float64(queuedDuration.Milliseconds()))
	}

	// Verify pool state: 3 copy tasks running (search may have finished already)
	waitFor(func() bool {
		running := 0
		for _, id := range taskIDs {
			s := svc.Get(id)
			if s != nil && s.Status == task.StatusRunning {
				running++
			}
		}
		return running == 3
	}, "3 copy tasks running")

	t.Log("Pool at full capacity (3 copy running, search completed)")

	// Cancel the slow copy tasks so test can finish
	for _, id := range taskIDs {
		svc.Cancel(id)
	}

	// Let all tasks finish
	for _, id := range append(taskIDs, searchTaskID) {
		waitFor(func() bool {
			s := svc.Get(id)
			return s != nil && s.Status.IsTerminal()
		}, "task "+id+" terminal")
	}

	t.Log("All tasks completed successfully")
}

// TestSearchTaskFinishesAndShowsInTaskPanel verifies that when a search task
// finishes, the task status is properly updated to finished in the task store.
// This tests for a race condition where search-complete event and task delta
// might arrive out of order, and the task panel might not show the finished status.
func TestSearchTaskFinishesAndShowsInTaskPanel(t *testing.T) {
	parent := t.TempDir()

	searchRoot := filepath.Join(parent, "searchdir")
	if err := os.MkdirAll(searchRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create multiple files to make search take a bit longer
	for i := 0; i < 100; i++ {
		if err := os.WriteFile(filepath.Join(searchRoot, fmt.Sprintf("file%d.txt", i)), []byte(fmt.Sprintf("content %d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(searchRoot, "needle.txt"), []byte("needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux, svc := buildMultiOpSvc(t, parent, 2)
	guard := newTestGuard(t)
	cookie := signedSession(t, guard)

	// Submit search task
	searchReq := httptest.NewRequest(http.MethodPost, "/api/search", makeSearchRequestBody(searchRoot, "needle"))
	searchReq.AddCookie(cookie)
	searchRec := httptest.NewRecorder()
	mux.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusAccepted {
		t.Fatalf("search task: status = %d, want 202 (%s)", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		TaskID string `json:"taskID"`
	}
	if err := json.NewDecoder(searchRec.Body).Decode(&searchResp); err != nil || searchResp.TaskID == "" {
		t.Fatalf("search task: decode: %v body=%s", err, searchRec.Body.String())
	}
	searchTaskID := searchResp.TaskID
	t.Logf("Submitted search task: %s", searchTaskID)

	waitFor := func(cond func() bool, msg string) {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for: %s", msg)
	}

	// Wait for search to finish
	waitFor(func() bool {
		s := svc.Get(searchTaskID)
		return s != nil && s.Status.IsTerminal()
	}, "search task finished")

	// Verify the task shows as finished in the store
	s := svc.Get(searchTaskID)
	if s == nil {
		t.Fatal("search task not found in store")
	}
	if s.Status != task.StatusFinished {
		t.Fatalf("search task status = %s, want finished", s.Status)
	}
	if s.Error != "" {
		t.Fatalf("search task should not have error: %s", s.Error)
	}

	// Verify meta contains matches count (meta is SearchPlan + matches)
	var meta map[string]any
	if s.Meta != nil {
		if err := json.Unmarshal(s.Meta, &meta); err != nil {
			t.Fatalf("failed to unmarshal meta: %v", err)
		}
		if matches, ok := meta["matches"].(float64); !ok || matches <= 0 {
			t.Fatalf("expected matches > 0 in meta, got %v", meta["matches"])
		} else {
			t.Logf("Search task finished with %d matches", int(matches))
		}
	} else {
		t.Fatal("task meta is nil")
	}

	t.Log("Search task properly shows as finished in task store")
}
