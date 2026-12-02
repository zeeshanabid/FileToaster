package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/ops"
)

// fsConfig is the subset of the runtime config the fs handlers need. It is
// decoupled from *config.Config so the handlers are easy to unit test.
type fsConfig struct {
	AllowedPaths []config.AllowedPath
}

func newFSConfig(cfg *config.Config) fsConfig {
	return fsConfig{AllowedPaths: cfg.AllowedPaths}
}

// serveRoots writes the configured allowed paths as name/path pairs the UI uses
// to build folder icons. Path is the already-resolved absolute directory.
func serveRoots(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	type rootJSON struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	paths := make([]string, 0, len(cfg.AllowedPaths))
	out := make([]rootJSON, 0, len(cfg.AllowedPaths))
	for _, ap := range cfg.AllowedPaths {
		if ap.Path == "" {
			continue
		}
		resolved := resolveRootPath(ap.Path)
		paths = append(paths, resolved)
		out = append(out, rootJSON{Name: ap.Name, Path: resolved})
	}
	// Sanity-check containment so a misconfigured root is reported, not served.
	fs.NewRoots(paths...)
	writeJSON(w, http.StatusOK, map[string]any{"allowed_paths": out})
}

// resolveRootPath canonicalizes a configured allowed root the same way requests
// are canonicalized (EvalSymlinks + Clean). A symlinked root such as /bin is
// served at its resolved target (e.g. /usr/bin) so the UI opens the directory
// actually referenced and containment comparisons stay consistent. A path that
// cannot be resolved falls back to its cleaned form so a stale root is still
// shown.
func resolveRootPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

// fsListRequest is the JSON body of a listing POST. The path travels in the
// request body, not the URL, so it is never truncated by URL length limits and
// never lands in access logs or proxy headers.
type fsListRequest struct {
	Path string `json:"path"`
}

// maxFsRequestSize caps the listing request body far above any real filesystem
// path, bounding request size without rejecting legitimate paths.
const maxFsRequestSize = 1 << 20 // 1 MiB

// serveFsList reads the `path` request field from the JSON body, confines it to
// the allowed roots, and returns the directory's entries plus the total size.
// Containment failures are reported with a message that does not leak internal
// paths.
func serveFsList(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	rawPath := req.Path
	if rawPath == "" {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	entries, err := fs.List(roots, rawPath)
	if err != nil {
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":    rawPath,
		"entries": entries,
	})
}

// pathsOf returns the resolved absolute paths of the config's allowed entries.
func pathsOf(cfg fsConfig) []string {
	paths := make([]string, 0, len(cfg.AllowedPaths))
	for _, ap := range cfg.AllowedPaths {
		if ap.Path != "" {
			paths = append(paths, ap.Path)
		}
	}
	return paths
}

// fsStatus maps an fs resolution error to an HTTP status and user-facing
// message.
func fsStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested path is outside the allowed folders"
	default:
		return http.StatusBadRequest, "could not read the requested path"
	}
}

// createStatus maps a Mkdir failure to a status and message, reusing the
// containment rule but with create-oriented wording for the other cases.
func createStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested location is outside the allowed folders"
	case errors.Is(err, fs.ErrExists):
		return http.StatusConflict, "a folder with that name already exists"
	case errors.Is(err, fs.ErrEmptyName):
		return http.StatusBadRequest, "a directory name is required"
	case errors.Is(err, fs.ErrInvalidName):
		return http.StatusBadRequest, "the directory name is not valid"
	default:
		return http.StatusBadRequest, "could not create the directory"
	}
}

type fsMkdirRequest struct {
	Parent string `json:"parent"`
	Name   string `json:"name"`
}

// serveFsMkdir creates a directory named `name` inside `parent`, confined to the
// allowed roots. It returns 201 with the created path, or a typed error status.
func serveFsMkdir(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsMkdirRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'parent' and 'name' request fields are required")
		return
	}
	if req.Parent == "" || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "the 'parent' and 'name' request fields are required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	if err := fs.Mkdir(roots, req.Parent, req.Name); err != nil {
		status, message := createStatus(err)
		writeError(w, status, message)
		return
	}

	created := filepath.Clean(filepath.Join(req.Parent, strings.TrimSpace(req.Name)))
	writeJSON(w, http.StatusCreated, map[string]any{"path": created})
}

// renameStatus maps a Rename failure to a status and message, reusing the
// containment rule but with rename-oriented wording for the other cases.
func renameStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested location is outside the allowed folders"
	case errors.Is(err, fs.RenameExists):
		return http.StatusConflict, "a file or folder with that name already exists"
	case errors.Is(err, fs.RenameEmptyName):
		return http.StatusBadRequest, "a rename name is required"
	case errors.Is(err, fs.RenameInvalidName):
		return http.StatusBadRequest, "the rename name is not valid"
	case errors.Is(err, fs.RenameNoPaths):
		return http.StatusBadRequest, "select one or more items to rename"
	default:
		return http.StatusBadRequest, "could not rename the selected item"
	}
}

type fsRenameRequest struct {
	Paths []string `json:"paths"`
	Name  string   `json:"name"`
}

// serveFsRename renames the selected paths to `name` (the first to the exact
// name, the rest to "name (N)"), confined to the allowed roots. It returns 200
// on success or a typed error status. Like mkdir, this is a synchronous single
// response, not a tracked task.
func serveFsRename(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'paths' and 'name' request fields are required")
		return
	}
	if len(req.Paths) == 0 || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "the 'paths' and 'name' request fields are required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	if err := fs.Rename(roots, req.Name, req.Paths); err != nil {
		status, message := renameStatus(err)
		writeError(w, status, message)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// fsInfoRequest is the JSON body of an information POST. It carries the list of
// selected paths (files and/or directories) to describe.
type fsInfoRequest struct {
	Paths []string `json:"paths"`
}

// serveFsInfo computes the information dialog payload for each selected path,
// confined to the allowed roots. Paths that cannot be resolved (outside the
// roots, missing, unreadable) are skipped; the surviving FileInfo values are
// returned so the UI can aggregate them.
func serveFsInfo(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsInfoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'paths' request field is required")
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "at least one path is required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	items := make([]fs.FileInfo, 0, len(req.Paths))
	for _, p := range req.Paths {
		info, err := fs.Info(roots, p)
		if err != nil {
			continue
		}
		items = append(items, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// fsValidatePathRequest is the JSON body for path validation.
type fsValidatePathRequest struct {
	Path string `json:"path"`
}

// serveFsValidatePath validates that a path is within the allowed roots and exists.
func serveFsValidatePath(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsValidatePathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	canonical, err := roots.Resolve(req.Path)
	if err != nil {
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}

	// Check if the path exists and is a directory
	info, err := os.Stat(canonical)
	if err != nil {
		writeError(w, http.StatusNotFound, "path does not exist")
		return
	}
	if !info.IsDir() {
		writeError(w, http.StatusBadRequest, "path is not a directory")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "path": canonical})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// fsSaveRequest is the JSON body for saving a file.
type fsSaveRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// fsArchiveInfoRequest is the JSON body for an archive info POST.
type fsArchiveInfoRequest struct {
	Path string `json:"path"`
}

// serveFsArchiveInfo returns information about an archive file (zip, tar, tar.gz)
// including the list of files and folders at the root level, counts, sizes, etc.
func serveFsArchiveInfo(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsArchiveInfoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	info, err := ops.ArchiveInfoResolve(roots, req.Path)
	if err != nil {
		if errors.Is(err, ops.ArchiveInfoUnsupportedFormat) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}

	writeJSON(w, http.StatusOK, info)
}

// serveFsSave saves content to a file, confined to the allowed roots.
func serveFsSave(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20) // 10 MiB max
	var req fsSaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' and 'content' request fields are required")
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	resolved, err := roots.Resolve(req.Path)
	if err != nil {
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}

	// Verify it's a file (not a directory)
	info, err := os.Stat(resolved)
	if err != nil {
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "cannot save to a directory")
		return
	}

	// Write the content to the file
	if err := os.WriteFile(resolved, []byte(req.Content), info.Mode()); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save file")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
