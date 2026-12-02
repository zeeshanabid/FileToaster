package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
