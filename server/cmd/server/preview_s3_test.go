package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/preview"
)

// previewTestConfig builds a previewConfig over a local temp root and a
// fake-backed S3 root holding a text file, a directory marker, and a
// non-previewable binary.
func previewTestConfig(t *testing.T) (previewConfig, string) {
	t.Helper()
	root := t.TempDir()
	fake := &apiFakeS3{objects: map[string][]byte{
		"media/clip.txt": []byte("0123456789"),
		"media/dir/":     {},
		"media/data.bin": []byte("binary"),
	}}
	s3Roots, err := s3fs.NewRootsWithClients(
		[]config.S3CompatibleRoot{{Name: "mybucket", Bucket: "bucket", AccessKey: "k", SecretKey: "s"}},
		map[string]s3fs.S3API{"mybucket": fake},
	)
	if err != nil {
		t.Fatal(err)
	}
	cfg := previewConfig{
		roots:    func() *fs.Roots { return fs.NewRoots(root) },
		s3:       func() *s3fs.Roots { return s3Roots },
		registry: preview.NewRegistry(),
	}
	return cfg, root
}

func TestParseByteRange(t *testing.T) {
	tests := []struct {
		name              string
		header            string
		size              int64
		wantStart         int64
		wantEnd           int64
		wantRange         bool
		wantUnsatisfiable bool
	}{
		{name: "empty header", header: "", size: 10, wantRange: false},
		{name: "other unit ignored", header: "items=0-4", size: 10, wantRange: false},
		{name: "multi range ignored", header: "bytes=0-1,4-5", size: 10, wantRange: false},
		{name: "missing dash ignored", header: "bytes0-4", size: 10, wantRange: false},
		{name: "non numeric ignored", header: "bytes=a-b", size: 10, wantRange: false},
		{name: "inverted range ignored", header: "bytes=5-2", size: 10, wantRange: false},
		{name: "zero suffix ignored", header: "bytes=-0", size: 10, wantRange: false},
		{name: "first-last", header: "bytes=2-5", size: 10, wantRange: true, wantStart: 2, wantEnd: 5},
		{name: "open end", header: "bytes=5-", size: 10, wantRange: true, wantStart: 5, wantEnd: 9},
		{name: "suffix", header: "bytes=-3", size: 10, wantRange: true, wantStart: 7, wantEnd: 9},
		{name: "suffix beyond size clamps", header: "bytes=-100", size: 10, wantRange: true, wantStart: 0, wantEnd: 9},
		{name: "end clamped to size", header: "bytes=8-100", size: 10, wantRange: true, wantStart: 8, wantEnd: 9},
		{name: "start past size unsatisfiable", header: "bytes=20-30", size: 10, wantRange: false, wantUnsatisfiable: true},
		{name: "open start past size unsatisfiable", header: "bytes=10-", size: 10, wantRange: false, wantUnsatisfiable: true},
		{name: "suffix on empty resource unsatisfiable", header: "bytes=-5", size: 0, wantRange: false, wantUnsatisfiable: true},
		{name: "range on empty resource unsatisfiable", header: "bytes=0-", size: 0, wantRange: false, wantUnsatisfiable: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rng, unsatisfiable := parseByteRange(tt.header, tt.size)
			if unsatisfiable != tt.wantUnsatisfiable {
				t.Errorf("unsatisfiable = %v, want %v", unsatisfiable, tt.wantUnsatisfiable)
			}
			if tt.wantRange {
				if rng == nil {
					t.Fatalf("parseByteRange(%q, %d) = nil range", tt.header, tt.size)
				}
				if rng.start != tt.wantStart || rng.end != tt.wantEnd {
					t.Errorf("range = %d-%d, want %d-%d", rng.start, rng.end, tt.wantStart, tt.wantEnd)
				}
			} else if rng != nil && !tt.wantUnsatisfiable {
				t.Errorf("parseByteRange(%q, %d) = %d-%d, want no range", tt.header, tt.size, rng.start, rng.end)
			}
		})
	}
}

func TestServePreviewS3IssuesToken(t *testing.T) {
	cfg, _ := previewTestConfig(t)
	rec := httptest.NewRecorder()
	servePreview(rec, httptest.NewRequest(http.MethodPost, "/api/preview",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"mybucket","path":"media/clip.txt"}}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Token == "" {
		t.Fatal("expected a token")
	}
	// The token must be bound to the server-internal virtual path.
	bound, kind, ok := cfg.registry.Get(body.Token)
	if !ok || bound != "/__s3__/mybucket/media/clip.txt" {
		t.Errorf("token bound to %q (ok=%v)", bound, ok)
	}
	if kind != preview.KindS3 {
		t.Errorf("token kind = %q, want %q", kind, preview.KindS3)
	}
}

func TestServePreviewS3Rejects(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
	}{
		{"unknown root", `{"path":{"type":"s3","root":"nope","path":"media/clip.txt"}}`, http.StatusBadRequest},
		{"non previewable", `{"path":{"type":"s3","root":"mybucket","path":"media/data.bin"}}`, http.StatusBadRequest},
		{"directory marker", `{"path":{"type":"s3","root":"mybucket","path":"media/dir/"}}`, http.StatusBadRequest},
		{"root itself", `{"path":{"type":"s3","root":"mybucket","path":""}}`, http.StatusBadRequest},
		{"missing object", `{"path":{"type":"s3","root":"mybucket","path":"media/nope.txt"}}`, http.StatusNotFound},
		{"traversal", `{"path":{"type":"s3","root":"mybucket","path":"../etc/passwd"}}`, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := previewTestConfig(t)
			rec := httptest.NewRecorder()
			servePreview(rec, httptest.NewRequest(http.MethodPost, "/api/preview",
				bytes.NewReader([]byte(tt.body))), cfg)
			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d body=%s", rec.Code, tt.status, rec.Body.String())
			}
		})
	}
}

func TestServePreviewLegacyStringIsLocal(t *testing.T) {
	cfg, root := previewTestConfig(t)
	file := filepath.Join(root, "note.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	servePreview(rec, httptest.NewRequest(http.MethodPost, "/api/preview",
		bytes.NewReader([]byte(`{"path":"`+file+`"}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	bound, kind, ok := cfg.registry.Get(body.Token)
	if !ok || bound != file {
		t.Errorf("token bound to %q (ok=%v), want %q", bound, ok, file)
	}
	if kind != preview.KindLocal {
		t.Errorf("token kind = %q, want %q", kind, preview.KindLocal)
	}
}

// previewTokenGET issues a request for /preview/{token} with an optional Range
// header, wiring the path value the way the router would.
func previewTokenGET(token, rng string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/preview/"+token, nil)
	r.SetPathValue("token", token)
	if rng != "" {
		r.Header.Set("Range", rng)
	}
	return r
}

func TestServePreviewTokenS3Streams(t *testing.T) {
	cfg, _ := previewTestConfig(t)
	token := cfg.registry.Issue("/__s3__/mybucket/media/clip.txt", preview.KindS3)

	tests := []struct {
		name             string
		rangeHeader      string
		wantStatus       int
		wantBody         string
		wantContentRange string
		wantLength       string
	}{
		{"full object", "", http.StatusOK, "0123456789", "", "10"},
		{"first-last", "bytes=2-5", http.StatusPartialContent, "2345", "bytes 2-5/10", "4"},
		{"open end", "bytes=8-", http.StatusPartialContent, "89", "bytes 8-9/10", "2"},
		{"suffix", "bytes=-3", http.StatusPartialContent, "789", "bytes 7-9/10", "3"},
		{"unsatisfiable", "bytes=20-30", http.StatusRequestedRangeNotSatisfiable, "", "bytes */10", ""},
		{"invalid syntax serves full", "bytes=abc", http.StatusOK, "0123456789", "", "10"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			servePreviewToken(rec, previewTokenGET(token, tt.rangeHeader), cfg)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if rec.Code == http.StatusOK {
				if got := rec.Body.String(); got != tt.wantBody {
					t.Errorf("body = %q, want %q", got, tt.wantBody)
				}
			}
			if tt.wantLength != "" {
				if got := rec.Header().Get("Content-Length"); got != tt.wantLength {
					t.Errorf("Content-Length = %q, want %q", got, tt.wantLength)
				}
			}
			if tt.wantContentRange != "" {
				if got := rec.Header().Get("Content-Range"); got != tt.wantContentRange {
					t.Errorf("Content-Range = %q, want %q", got, tt.wantContentRange)
				}
			}
			if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
				t.Errorf("Accept-Ranges = %q, want bytes", got)
			}
			// Error responses carry a JSON error body, not media headers.
			if tt.wantStatus < 400 {
				if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
					t.Errorf("Content-Type = %q, want text/plain", got)
				}
			}
		})
	}
}

func TestServePreviewTokenS3ObjectGone(t *testing.T) {
	cfg, _ := previewTestConfig(t)
	token := cfg.registry.Issue("/__s3__/mybucket/media/deleted.txt", preview.KindS3)
	rec := httptest.NewRecorder()
	servePreviewToken(rec, previewTokenGET(token, ""), cfg)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestServePreviewTokenLocalRange(t *testing.T) {
	cfg, root := previewTestConfig(t)
	file := filepath.Join(root, "hello.txt")
	if err := os.WriteFile(file, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	token := cfg.registry.Issue(file, preview.KindLocal)

	rec := httptest.NewRecorder()
	servePreviewToken(rec, previewTokenGET(token, "bytes=0-4"), cfg)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", rec.Code)
	}
	if got := rec.Body.String(); got != "hello" {
		t.Errorf("body = %q, want %q", got, "hello")
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 0-4/11" {
		t.Errorf("Content-Range = %q, want %q", got, "bytes 0-4/11")
	}
	if got := rec.Header().Get("Content-Length"); got != "5" {
		t.Errorf("Content-Length = %q, want 5", got)
	}

	rec = httptest.NewRecorder()
	servePreviewToken(rec, previewTokenGET(token, ""), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "hello world" {
		t.Errorf("body = %q, want %q", got, "hello world")
	}
}

// TestRangeHeaderRendering guards the S3 Range parameter format.
func TestRangeHeaderRendering(t *testing.T) {
	if got := rangeHeader(nil); got != nil {
		t.Errorf("rangeHeader(nil) = %v, want nil", aws.ToString(got))
	}
	if got := rangeHeader(&byteRange{start: 2, end: 5}); aws.ToString(got) != "bytes=2-5" {
		t.Errorf("rangeHeader = %q, want %q", aws.ToString(got), "bytes=2-5")
	}
}
