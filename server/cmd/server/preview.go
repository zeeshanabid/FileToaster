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
// /preview/{token}, which streams the file; the source path never leaves the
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
		writeError(w, http.StatusBadRequest, "select a file to preview")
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
	// Check if it's a previewable file (image or text)
	if !isPreviewableFile(resolved) {
		writeError(w, http.StatusBadRequest, "selected file cannot be previewed")
		return
	}
	token := cfg.registry.Issue(resolved)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// servePreviewToken handles GET /preview/{token}. It looks up the token and
// streams the bound file. The token is NOT consumed, so it can be used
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
	// Set headers for streaming
	w.Header().Set("Content-Type", mimeTypeForPath(path))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Cache-Control", "public, max-age=3600") // Allow caching for 1 hour
	w.Header().Set("Accept-Ranges", "bytes")
	// Stream the file
	_, _ = io.Copy(w, f)
}

// PreviewTextExtensions returns the list of text file extensions that can be previewed.
// The extensions are returned without the leading dot (e.g., "txt", "md").
func PreviewTextExtensions() []string {
	return []string{
		"txt", "md", "log", "json", "yaml", "yml", "xml", "csv",
		"html", "htm", "css", "js", "ts", "jsx", "tsx", "mjs",
		"py", "rs", "go", "java", "c", "cpp", "h", "hpp", "cc", "cxx",
		"sh", "bash", "bashrc", "zsh", "zshrc", "fish", "profile",
		"toml", "ini", "cfg", "conf", "properties",
		"sql", "php", "rb", "pl", "lua", "vim",
		"dockerfile", "gitignore", "gitattributes", "editorconfig",
		"env", "env.example", "eslintrc", "prettierrc", "babelrc", "stylelintrc",
		"markdown", "rst", "tex", "adoc", "asciidoc",
	}
}

// PreviewImageExtensions returns the list of image file extensions that can be previewed.
// The extensions are returned without the leading dot (e.g., "jpg", "png").
func PreviewImageExtensions() []string {
	return []string{
		"jpg", "jpeg", "png", "gif", "webp", "bmp", "svg",
		"tif", "tiff", "ico", "heic", "avif", "jxl",
	}
}

// PreviewVideoExtensions returns the list of video file extensions that can be previewed.
// The extensions are returned without the leading dot (e.g., "mp4", "webm").
func PreviewVideoExtensions() []string {
	return []string{
		"mp4", "webm", "ogg", "mov", "mkv", "avi", "m4v", "mpg", "mpeg", "3gp", "flv", "wmv",
	}
}

// isPreviewableFile checks if the file extension is a known previewable format (image, text, or video).
func isPreviewableFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return false
	}
	ext = ext[1:] // Remove leading dot
	for _, e := range PreviewTextExtensions() {
		if e == ext {
			return true
		}
	}
	for _, e := range PreviewImageExtensions() {
		if e == ext {
			return true
		}
	}
	for _, e := range PreviewVideoExtensions() {
		if e == ext {
			return true
		}
	}
	return false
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
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".ogg", ".ogv":
		return "video/ogg"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mpg", ".mpeg":
		return "video/mpeg"
	case ".3gp":
		return "video/3gpp"
	case ".flv":
		return "video/x-flv"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".txt", ".log", ".md", ".markdown", ".rst", ".adoc", ".asciidoc", ".tex":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".yaml", ".yml":
		return "application/yaml; charset=utf-8"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".ts", ".tsx":
		return "text/x-typescript; charset=utf-8"
	case ".jsx":
		return "text/jsx; charset=utf-8"
	case ".py":
		return "text/x-python; charset=utf-8"
	case ".rs":
		return "text/x-rust; charset=utf-8"
	case ".go":
		return "text/x-go; charset=utf-8"
	case ".java":
		return "text/x-java; charset=utf-8"
	case ".c", ".h":
		return "text/x-c; charset=utf-8"
	case ".cpp", ".hpp", ".cc", ".cxx":
		return "text/x-c++; charset=utf-8"
	case ".sh", ".bash", ".zsh", ".fish":
		return "application/x-sh; charset=utf-8"
	case ".toml":
		return "application/toml; charset=utf-8"
	case ".ini", ".cfg", ".conf", ".properties":
		return "text/plain; charset=utf-8"
	case ".sql":
		return "application/sql; charset=utf-8"
	case ".php":
		return "application/x-httpd-php; charset=utf-8"
	case ".rb":
		return "text/x-ruby; charset=utf-8"
	case ".pl":
		return "text/x-perl; charset=utf-8"
	case ".lua":
		return "text/x-lua; charset=utf-8"
	case ".vim":
		return "text/x-vim; charset=utf-8"
	case ".dockerfile":
		return "text/x-dockerfile; charset=utf-8"
	case ".gitignore", ".gitattributes", ".editorconfig":
		return "text/plain; charset=utf-8"
	case ".env", ".env.example":
		return "text/plain; charset=utf-8"
	case ".eslintrc", ".prettierrc", ".babelrc", ".stylelintrc":
		return "application/json; charset=utf-8"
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
		return "could not open file"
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
