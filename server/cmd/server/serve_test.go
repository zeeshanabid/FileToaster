package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestInjectThemeAttribute verifies the data-theme attribute is injected into
// the root <html> tag, that an existing value is replaced (so injection stays
// idempotent), and that input without an <html> tag is returned unchanged.
func TestInjectThemeAttribute(t *testing.T) {
	cases := map[string]struct {
		html  string
		theme string
		want  string
	}{
		"injects into a plain html tag": {
			html:  `<html lang="en"><head></head></html>`,
			theme: "mint",
			want:  `<html data-theme="mint" lang="en"><head></head></html>`,
		},
		"replaces a trailing data-theme": {
			html:  `<html lang="en" data-theme="indigo"><head></head></html>`,
			theme: "mint",
			want:  `<html data-theme="mint" lang="en"><head></head></html>`,
		},
		"replaces a leading data-theme": {
			html:  `<html data-theme="indigo" lang="en"><head></head></html>`,
			theme: "mint",
			want:  `<html data-theme="mint" lang="en"><head></head></html>`,
		},
		"returns input unchanged without an html tag": {
			html:  `<div>no html here</div>`,
			theme: "mint",
			want:  `<div>no html here</div>`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := injectThemeAttribute(tc.html, tc.theme)
			if got != tc.want {
				t.Errorf("injectThemeAttribute(%q, %q)\n got: %q\nwant: %q", tc.html, tc.theme, got, tc.want)
			}
		})
	}
}

// TestServeIndexWithTheme verifies the SPA entry page is served with the
// configured theme baked into the <html> tag, plus the right content type and
// no-store caching (the page varies with the theme).
func TestServeIndexWithTheme(t *testing.T) {
	rec := httptest.NewRecorder()
	serveIndexWithTheme(rec, "mint")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content-type = %q, want text/html", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("cache-control = %q, want no-cache", cc)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-theme="mint"`) {
		t.Errorf("served index.html missing data-theme=\"mint\"; body:\n%s", body)
	}
}