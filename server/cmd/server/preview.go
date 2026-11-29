// Package main provides the HTTP handlers for image preview endpoints.
// POST /api/preview issues a one-time token for an image file.
// GET /preview/{token} streams the image file.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filetoaster/internal/fs"
	"filetoaster/internal/preview"
)

// maxPreviewRequestSize bounds the preview request body (a single path).
const maxPreviewRequestSize = 1 << 20 // 1 MiB

// previewStaleAfter is how long an issued-but-unfetched token is tolerated before
// the background sweep drops it. previewSweepInterval is how often that sweep runs.
const (
	previewStaleAfter    = 10 * time.Minute
	previewSweepInterval = 1 * time.Minute
)

// previewConfig is the runtime state the preview handlers need: a roots factory
// and a token registry.
type previewConfig struct {
	roots    func() *fs.Roots
	registry *preview.Registry
}

func newPreviewConfig(roots func() *fs.Roots, registry *preview.Registry) previewConfig {
	return previewConfig{roots: roots, registry: registry}
}

// previewRequest is the JSON body of a preview POST: the selected source path.
type previewRequest struct {
	Path string `json:"path"`
}

// servePreview handles POST /api/preview. It confines the single selected file
// to the allowed roots and returns a token. The client then loads
// /preview/{token}, which streams the image; the source path never leaves the
// POST body, so the preview endpoint can be confined server-side to its bound file.
func servePreview(w http.ResponseWriter, r *http.Request, cfg previewConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPreviewRequestSize)
	var req previewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Path = strings.TrimSpace(req.Path)
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "select an image to preview")
		return
	}
	roots := cfg.roots()
	resolved, err := roots.Resolve(req.Path)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	// Verify it's a file (not a directory)
	info, err := os.Stat(resolved)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "preview operates on a file, not a folder")
		return
	}
	// Check if it's an image file by extension
	if !isImageFile(resolved) {
		writeError(w, http.StatusBadRequest, "selected file is not an image")
		return
	}
	token := cfg.registry.Issue(resolved)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// servePreviewToken handles GET /preview/{token}. It looks up the token and
// streams the bound image file. The token is NOT consumed, so it can be used
// multiple times (e.g., on window resize or reload).
func servePreviewToken(w http.ResponseWriter, r *http.Request, cfg previewConfig) {
	token := r.PathValue("token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing token")
		return
	}
	path, ok := cfg.registry.Get(token)
	if !ok {
		writeError(w, http.StatusNotFound, "this preview link is no longer valid")
		return
	}
	// Open the file
	f, err := os.Open(path)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	defer f.Close()
	// Get file info for Content-Length
	info, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not stat file")
		return
	}
	// Set headers for image streaming
	w.Header().Set("Content-Type", mimeTypeForPath(path))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Cache-Control", "public, max-age=3600") // Allow caching for 1 hour
	w.Header().Set("Accept-Ranges", "bytes")
	// Stream the file
	_, _ = io.Copy(w, f)
}

// isImageFile checks if the file extension is a known image format.
func isImageFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg", ".tif", ".tiff", ".ico", ".heic", ".avif", ".jxl":
		return true
	default:
		return false
	}
}

// mimeTypeForPath returns the MIME type for the given file extension.
func mimeTypeForPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".ico":
		return "image/x-icon"
	case ".heic":
		return "image/heic"
	case ".avif":
		return "image/avif"
	case ".jxl":
		return "image/jxl"
	default:
		return "application/octet-stream"
	}
}

// previewStatus maps an fs resolution error to an HTTP status.
func previewStatus(err error) int {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

// previewMessage maps an fs resolution error to a user-facing message.
func previewMessage(err error) string {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots):
		return "access denied: path is outside allowed folders"
	default:
		return "could not open image"
	}
}

// previewCleanup owns the background token age sweep. The sweep runs on a ticker
// and removes tokens older than staleAfter.
type previewCleanup struct {
	cancel func()
	done   chan struct{}
}

// startPreviewCleanup removes tokens older than staleAfter on a ticker ticking
// at interval. Returns a handle to stop the sweep.
func startPreviewCleanup(registry *preview.Registry, staleAfter, interval time.Duration) previewCleanup {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				registry.Sweep(staleAfter)
			case <-ctx.Done():
				return
			}
		}
	}()
	return previewCleanup{cancel: cancel, done: done}
}