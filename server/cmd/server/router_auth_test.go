package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filetoaster/internal/auth"
	"filetoaster/internal/config"
)

// newTestRouter builds the production router over a throwaway config so tests can
// exercise the real route wiring — including the auth middleware — without
// binding a port. The task pool and the background sweeps are stopped when the
// test ends.
func newTestRouter(t *testing.T) (*router, *auth.Guard) {
	t.Helper()
	root := t.TempDir()
	tmp := filepath.Join(t.TempDir(), "uploads")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatalf("create tmp_dir: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.AllowedPaths = []config.AllowedPath{{Name: "Files", Path: root}}
	cfg.TMPDir = tmp
	cfg.SessionSecret = "test-secret"
	cfg.AdminUser = auth.DefaultUser

	adminHash, err := auth.HashPassword(auth.DefaultPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	guard, err := auth.NewGuard(cfg.SessionSecret, cfg.AdminUser, adminHash, false, time.Hour)
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}

	rt := buildRouter(cfg, guard, discardLogger())
	t.Cleanup(func() {
		rt.taskService.Shutdown(context.Background())
		rt.uploadCleanup.cancel()
		<-rt.uploadCleanup.done
		rt.downloadCleanup.cancel()
		<-rt.downloadCleanup.done
		rt.previewCleanup.cancel()
		<-rt.previewCleanup.done
	})
	return rt, guard
}

// testSessionCookie issues a valid session cookie signed with the test secret.
func testSessionCookie(t *testing.T) *http.Cookie {
	t.Helper()
	token, err := auth.Issue("test-secret", auth.DefaultUser, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: token}
}

// TestChangePasswordRouteRequiresSession proves POST /api/auth/change-password is
// wrapped in guard.Middleware: without a valid session cookie the request is
// rejected with 401 and the admin password is left untouched, while a request
// carrying a session cookie goes through and rotates the password.
func TestChangePasswordRouteRequiresSession(t *testing.T) {
	rt, guard := newTestRouter(t)
	const body = `{"current_password":"admin","new_password":"pwned123"}`

	t.Run("no cookie is rejected and the password is unchanged", func(t *testing.T) {
		rec := httptest.NewRecorder()
		rt.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/change-password",
			strings.NewReader(body)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
		if !guard.CheckPassword(auth.DefaultPassword) {
			t.Fatal("the admin password must still be the original after an unauthenticated attempt")
		}
		if guard.CheckPassword("pwned123") {
			t.Fatal("the password must not have been changed by an unauthenticated attempt")
		}
	})

	t.Run("tampered cookie is rejected", func(t *testing.T) {
		cookie := testSessionCookie(t)
		cookie.Value = strings.Replace(cookie.Value, ".", "_", 1)
		req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password", strings.NewReader(body))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		rt.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
		if !guard.CheckPassword(auth.DefaultPassword) {
			t.Fatal("the admin password must be unchanged after a tampered-cookie attempt")
		}
	})

	t.Run("valid session rotates the password", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password", strings.NewReader(body))
		req.AddCookie(testSessionCookie(t))
		rec := httptest.NewRecorder()
		rt.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !guard.CheckPassword("pwned123") {
			t.Fatal("the new password must be accepted after an authenticated change")
		}
		if guard.CheckPassword(auth.DefaultPassword) {
			t.Fatal("the old password must be rejected after an authenticated change")
		}
	})
}

// TestConfigRouteRequiresSession proves GET /api/config is auth-gated: an
// unauthenticated request gets 401 and no application data, while a request with
// a valid session cookie receives the config payload.
func TestConfigRouteRequiresSession(t *testing.T) {
	rt, _ := newTestRouter(t)

	t.Run("no cookie leaks nothing", func(t *testing.T) {
		rec := httptest.NewRecorder()
		rt.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "uploadChunkSize") {
			t.Fatalf("unauthenticated response must not carry config data; body=%s", rec.Body.String())
		}
	})

	t.Run("valid session receives the config", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
		req.AddCookie(testSessionCookie(t))
		rec := httptest.NewRecorder()
		rt.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			UploadChunkSize     int64  `json:"uploadChunkSize"`
			MaxConcurrentChunks int    `json:"maxConcurrentChunkUploads"`
			Theme               string `json:"theme"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode config body: %v (body=%s)", err, rec.Body.String())
		}
		if out.UploadChunkSize <= 0 || out.MaxConcurrentChunks < 1 {
			t.Fatalf("config payload missing sizing values: %+v", out)
		}
	})
}

// TestLoginThenConfigFlow proves the intended post-login contract end to end: the
// login endpoint stays public, and the session cookie it issues unlocks
// GET /api/config — the SPA must not read the config before that point. It also
// pins that /api/auth/status stays self-guarded.
func TestLoginThenConfigFlow(t *testing.T) {
	rt, _ := newTestRouter(t)

	// Login is public and issues a session cookie.
	rec := httptest.NewRecorder()
	rt.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"admin"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var session *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			session = c
		}
	}
	if session == nil || session.Value == "" {
		t.Fatal("login must issue a session cookie")
	}

	// The issued cookie unlocks /api/config.
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(session)
	rec2 := httptest.NewRecorder()
	rt.mux.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("config status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}

	// The session-hydration endpoint stays self-guarded: 401 without a cookie.
	rec3 := httptest.NewRecorder()
	rt.mux.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/auth/status", nil))
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("status status = %d, want 401", rec3.Code)
	}
}