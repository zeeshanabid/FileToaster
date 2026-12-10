// Package main provides the HTTP handlers for the file preview endpoints.
// POST /api/preview issues a token for a previewable file (image, video, or
// text) on a local or S3 root. GET /preview/{token} streams the file with
// Range support so media players can seek.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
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

// previewConfig is the runtime state the preview handlers need: a local roots
// factory, the S3 root set (nil when none are configured), and a token
// registry.
type previewConfig struct {
	roots    func() *fs.Roots
	s3       func() *s3fs.Roots
	registry *preview.Registry
}

func newPreviewConfig(roots func() *fs.Roots, s3 func() *s3fs.Roots, registry *preview.Registry) previewConfig {
	return previewConfig{roots: roots, s3: s3, registry: registry}
}

// previewRequest is the JSON body of a preview POST: the selected file as a
// typed path reference (a bare string stays a local path for old clients).
type previewRequest struct {
	Path pathref.PathRef `json:"path"`
}

// servePreview handles POST /api/preview. It confines the single selected file
// to the allowed roots (local or S3) and returns a token. The client then
// loads /preview/{token}, which streams the file; the source path never leaves
// the POST body, so the preview endpoint can be confined server-side to its
// bound file.
func servePreview(w http.ResponseWriter, r *http.Request, cfg previewConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPreviewRequestSize)
	var req previewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !req.Path.Valid() {
		writeError(w, http.StatusBadRequest, "select a file to preview")
		return
	}
	if req.Path.IsS3() {
		servePreviewS3Request(w, r, cfg, req.Path)
		return
	}
	roots := cfg.roots()
	resolved, err := roots.Resolve(req.Path.Path)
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
	// Check if it's a previewable file (image, video, or text)
	if !isPreviewableFile(resolved) {
		writeError(w, http.StatusBadRequest, "selected file cannot be previewed")
		return
	}
	token := cfg.registry.Issue(resolved, preview.KindLocal)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// servePreviewS3Request issues a preview token for an S3 object: it validates
// the configured root, that the key names an existing file object (not a
// directory marker or the root itself), and that its extension is previewable.
// The token is bound to the server-internal virtual path (/s3/{root}/{key}).
func servePreviewS3Request(w http.ResponseWriter, r *http.Request, cfg previewConfig, ref pathref.PathRef) {
	s3Roots := cfg.s3()
	if s3Roots == nil || s3Roots.Root(ref.Root) == nil {
		writeError(w, http.StatusBadRequest, "the requested s3 root does not exist")
		return
	}
	// The root itself and directory-marker keys (trailing slash) name
	// folders, not files. Check the raw path: Virtual() strips trailing
	// slashes, so the marker form would be lost after resolution.
	rawPath := strings.TrimSpace(ref.Path)
	if rawPath == "" || strings.HasSuffix(rawPath, "/") {
		writeError(w, http.StatusBadRequest, "preview operates on a file, not a folder")
		return
	}
	root, key, err := s3Roots.Resolve(ref.Virtual())
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	size, err := root.HeadSize(r.Context(), key)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	if size < 0 {
		writeError(w, http.StatusNotFound, "path does not exist")
		return
	}
	if !isPreviewableFile(key) {
		writeError(w, http.StatusBadRequest, "selected file cannot be previewed")
		return
	}
	token := cfg.registry.Issue(ref.Virtual(), preview.KindS3)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// servePreviewToken handles GET /preview/{token}. It looks up the token and
// streams the bound file — local or S3 — with Range support so images, text,
// and video can stream and seek. The token is NOT consumed, so it can be used
// multiple times (e.g., on window resize or reload).
func servePreviewToken(w http.ResponseWriter, r *http.Request, cfg previewConfig) {
	token := r.PathValue("token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing token")
		return
	}
	path, kind, ok := cfg.registry.Get(token)
	if !ok {
		writeError(w, http.StatusNotFound, "this preview link is no longer valid")
		return
	}
	if kind == preview.KindS3 {
		streamS3PreviewObject(w, r, cfg, path)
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
	// Set headers for streaming; ServeContent honors the Range header and
	// answers 206 Partial Content (or 416) for byte-range requests.
	w.Header().Set("Content-Type", mimeTypeForPath(path))
	w.Header().Set("Cache-Control", "public, max-age=3600") // Allow caching for 1 hour
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// streamS3PreviewObject streams a bound S3 object to the client. A Range
// request is forwarded to GetObject (a single byte range), answered with
// 206 Partial Content and a Content-Range header; an unsatisfiable range gets
// 416. Without a Range header the whole object streams with 200.
func streamS3PreviewObject(w http.ResponseWriter, r *http.Request, cfg previewConfig, vpath string) {
	s3Roots := cfg.s3()
	if s3Roots == nil {
		writeError(w, http.StatusInternalServerError, "s3 roots are not available")
		return
	}
	root, key, err := s3Roots.Resolve(vpath)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	size, err := root.HeadSize(r.Context(), key)
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	if size < 0 {
		// The object was deleted after the token was issued.
		writeError(w, http.StatusNotFound, "the file is no longer available")
		return
	}
	w.Header().Set("Content-Type", mimeTypeForPath(key))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Accept-Ranges", "bytes")

	rng, unsatisfiable := parseByteRange(r.Header.Get("Range"), size)
	if unsatisfiable {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "range not satisfiable")
		return
	}
	resp, err := root.Client.GetObject(r.Context(), &s3.GetObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
		Range:  rangeHeader(rng),
	})
	if err != nil {
		writeError(w, previewStatus(err), previewMessage(err))
		return
	}
	defer resp.Body.Close()
	if rng != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rng.start, rng.end, size))
		w.Header().Set("Content-Length", strconv.FormatInt(rng.end-rng.start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	_, _ = io.Copy(w, resp.Body)
}

// rangeHeader renders a resolved byte range as the S3 GetObject Range
// parameter ("bytes=start-end"), or nil for a full-object read.
func rangeHeader(rng *byteRange) *string {
	if rng == nil {
		return nil
	}
	return aws.String(fmt.Sprintf("bytes=%d-%d", rng.start, rng.end))
}

// byteRange is a resolved single HTTP byte range (inclusive on both ends).
type byteRange struct {
	start int64
	end   int64
}

// parseByteRange parses an HTTP Range header against a resource of the given
// size. It supports the single-range forms media players use ("bytes=start-end",
// "bytes=start-", "bytes=-suffix"). Multiple ranges, other units, and invalid
// syntax are ignored (rng is nil, the full body is served), matching how
// http.ServeContent treats them. A syntactically valid range outside the
// resource reports unsatisfiable=true so the caller can answer 416.
func parseByteRange(header string, size int64) (rng *byteRange, unsatisfiable bool) {
	header = strings.TrimSpace(header)
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		return nil, false
	}
	spec := strings.TrimSpace(header[len(prefix):])
	// Multi-range requests are ignored: serve the whole body instead.
	if strings.Contains(spec, ",") {
		return nil, false
	}
	dash := strings.Index(spec, "-")
	if dash < 0 {
		return nil, false
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])
	if startStr == "" {
		// Suffix range: the last N bytes.
		n, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || n <= 0 {
			return nil, false
		}
		if size <= 0 {
			return nil, true
		}
		start := size - n
		if start < 0 {
			start = 0
		}
		return &byteRange{start: start, end: size - 1}, false
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 {
		return nil, false
	}
	if start >= size {
		return nil, true
	}
	end := size - 1
	if endStr != "" {
		parsedEnd, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || parsedEnd < start {
			return nil, false
		}
		if parsedEnd < end {
			end = parsedEnd
		}
	}
	return &byteRange{start: start, end: end}, false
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

// previewStatus maps an fs or s3fs resolution error to an HTTP status.
func previewStatus(err error) int {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots), errors.Is(err, s3fs.ErrOutsideRoots):
		return http.StatusForbidden
	case errors.Is(err, s3fs.ErrNotFound):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}

// previewMessage maps an fs or s3fs resolution error to a user-facing message.
func previewMessage(err error) string {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots), errors.Is(err, s3fs.ErrOutsideRoots):
		return "access denied: path is outside allowed folders"
	case errors.Is(err, s3fs.ErrNotFound):
		return "path does not exist"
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
