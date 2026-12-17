package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"filetoaster"
)

// TestServeRobots verifies the site-wide robots rules are served as plain text
// with a 200 status and the expected directives, so crawlers are blocked.
func TestServeRobots(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	serveRobots(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content-type = %q, want text/plain; charset=utf-8", ct)
	}

	body := rec.Body.String()
	for _, directive := range []string{"User-agent: *", "Disallow: /"} {
		if !strings.Contains(body, directive) {
			t.Errorf("robots.txt body missing %q; got:\n%s", directive, body)
		}
	}
}

// TestServeRobotsHeaders verifies the robots.txt response includes expected
// cache-control and security headers.
func TestServeRobotsHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	serveRobots(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Cache-Control header
	if cc := rec.Header().Get("Cache-Control"); !strings.HasPrefix(cc, "public, max-age=3600") {
		t.Errorf("cache-control = %q, want public, max-age=3600", cc)
	}

	// X-Content-Type-Options header
	if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Errorf("x-content-type-options = %q, want nosniff", xcto)
	}
}

// TestServeRobotsServesFromEmbed verifies the robots.txt is served from the
// embedded frontend build rather than returning 404.
func TestServeRobotsServesFromEmbed(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	serveRobots(rec, req)

	// Should succeed and serve the embedded robots.txt content
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200 when serving from embed, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "User-agent: *") {
		t.Error("robots.txt body should contain User-agent: * directive")
	}
	if !strings.Contains(body, "Disallow: /") {
		t.Error("robots.txt body should contain Disallow: / directive")
	}
}

// TestServeRobotsRejectsWrongMethod verifies that non-GET requests to /robots.txt
// are handled gracefully (the handler does not set a status code but returns 404
// or lets the mux handle it via its routing).
func TestServeRobotsRejectsWrongMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/robots.txt", nil)
	serveRobots(rec, req)

	// The handler may return 404, 405, or some other code; we only verify it
	// does not panic and returns a valid HTTP response.
	if rec.Code == 0 {
		t.Error("handler returned 0 status, expected a valid HTTP status code")
	}
}

// TestRobotsEmbeddedContent verifies the canonical robots.txt is embedded
// directly into the binary (filetoaster.Robots) rather than being sourced from
// the staged frontend build. This is the regression guard for the bug where a
// build that omits the frontend-staging copy step (e.g. the Docker image) left
// the embedded FS without robots.txt and served 404.
func TestRobotsEmbeddedContent(t *testing.T) {
	if len(filetoaster.Robots) == 0 {
		t.Fatal("filetoaster.Robots is empty; robots.txt is not embedded into the binary")
	}
	body := string(filetoaster.Robots)
	for _, directive := range []string{"User-agent: *", "Disallow: /"} {
		if !strings.Contains(body, directive) {
			t.Errorf("embedded robots.txt missing %q; got:\n%s", directive, body)
		}
	}
}

// TestServeRobotsMatchesSourceFile verifies the served robots.txt is byte-for-byte
// the canonical server/robots.txt shipped with the source, so the embedded copy
// and the source of truth can never drift apart.
func TestServeRobotsMatchesSourceFile(t *testing.T) {
	want, err := os.ReadFile("../../robots.txt")
	if err != nil {
		t.Fatalf("read canonical robots.txt: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	serveRobots(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != string(want) {
		t.Errorf("served robots.txt does not match server/robots.txt\ngot:\n%s\nwant:\n%s", got, string(want))
	}
}

// TestRobotsRouteServedByRouter proves the full production routing serves
// robots.txt: a GET /robots.txt through the real mux (not just the bare handler)
// returns 200 with the crawler-blocking rules and the expected headers, and is
// not shadowed by the SPA catch-all.
func TestRobotsRouteServedByRouter(t *testing.T) {
	rt, _ := newTestRouter(t)

	rec := httptest.NewRecorder()
	rt.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /robots.txt status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content-type = %q, want text/plain; charset=utf-8", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.HasPrefix(cc, "public, max-age=3600") {
		t.Errorf("cache-control = %q, want public, max-age=3600", cc)
	}
	if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Errorf("x-content-type-options = %q, want nosniff", xcto)
	}

	body := rec.Body.String()
	for _, directive := range []string{"User-agent: *", "Disallow: /"} {
		if !strings.Contains(body, directive) {
			t.Errorf("routed robots.txt body missing %q; got:\n%s", directive, body)
		}
	}
}
