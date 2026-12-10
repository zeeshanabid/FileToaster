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
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
)

// fsConfig is the subset of the runtime config the fs handlers need. It is
// decoupled from *config.Config so the handlers are easy to unit test. S3 is
// the built S3 root set (nil when no S3 roots are configured); building the
// clients once at startup keeps request handling off the credential path.
type fsConfig struct {
	AllowedPaths      []config.AllowedPath
	S3CompatibleRoots []config.S3CompatibleRoot
	S3                *s3fs.Roots
}

func newFSConfig(cfg *config.Config) fsConfig {
	fc := fsConfig{AllowedPaths: cfg.AllowedPaths, S3CompatibleRoots: cfg.S3CompatibleRoots}
	if len(cfg.S3CompatibleRoots) > 0 {
		if roots, err := s3fs.NewRoots(cfg.S3CompatibleRoots); err == nil {
			fc.S3 = roots
		}
	}
	return fc
}

// s3Roots returns the configured S3 roots, or an error when none are
// available for an S3-typed request.
func (c fsConfig) s3Roots() (*s3fs.Roots, error) {
	if c.S3 == nil {
		return nil, errors.New("no s3 roots are configured")
	}
	return c.S3, nil
}

// requireS3Root validates that a typed reference names a configured S3 root,
// writing a 400 and returning false when it does not. Local references always
// pass.
func (c fsConfig) requireS3Root(w http.ResponseWriter, ref pathref.PathRef) bool {
	if !ref.IsS3() {
		return true
	}
	if c.S3 == nil || c.S3.Root(ref.Root) == nil {
		writeError(w, http.StatusBadRequest, "the requested s3 root does not exist")
		return false
	}
	return true
}

// serveRoots writes the configured roots as name/path pairs the UI uses to
// build folder icons: allowed_paths for local roots and s3_roots for
// S3-compatible roots. Path is the already-resolved absolute directory for
// local roots; S3 roots expose their name and bucket (never credentials).
func serveRoots(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	type rootJSON struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	type s3RootJSON struct {
		Name   string `json:"name"`
		Bucket string `json:"bucket"`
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
	s3Out := make([]s3RootJSON, 0, len(cfg.S3CompatibleRoots))
	for _, root := range cfg.S3CompatibleRoots {
		if strings.TrimSpace(root.Name) == "" {
			continue
		}
		s3Out = append(s3Out, s3RootJSON{Name: root.Name, Bucket: root.Bucket})
	}
	// Sanity-check containment so a misconfigured root is reported, not served.
	fs.NewRoots(paths...)
	writeJSON(w, http.StatusOK, map[string]any{"allowed_paths": out, "s3_roots": s3Out})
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
// never lands in access logs or proxy headers. Path is a typed reference: a
// bare string (local) or {type, root, path} for an S3 root.
type fsListRequest struct {
	Path pathref.PathRef `json:"path"`
}

// maxFsRequestSize caps the listing request body far above any real filesystem
// path, bounding request size without rejecting legitimate paths.
const maxFsRequestSize = 1 << 20 // 1 MiB

// serveFsList reads the typed `path` request field from the JSON body, routes
// it to the local or S3 filesystem, and returns the directory's entries plus
// the total size. Containment failures are reported with a message that does
// not leak internal paths.
func serveFsList(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if !req.Path.Valid() {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if !cfg.requireS3Root(w, req.Path) {
		return
	}

	var (
		entries []fs.Entry
		err     error
	)
	if req.Path.IsS3() {
		s3Roots, serr := cfg.s3Roots()
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "s3 roots are not available")
			return
		}
		entries, err = s3fs.List(r.Context(), s3Roots, req.Path.Virtual())
		if err == nil {
			typed := make([]fs.Entry, 0, len(entries))
			for _, e := range entries {
				typed = append(typed, typeS3Entry(e))
			}
			entries = typed
		}
	} else {
		roots := fs.NewRoots(pathsOf(cfg)...)
		entries, err = fs.List(roots, req.Path.Path)
	}
	if err != nil {
		status, message := fsStatus(err)
		writeError(w, status, message)
		return
	}

	echo := req.Path.Path
	if req.Path.IsS3() {
		echo = trimRefPath(req.Path.Path)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    echo,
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
// message. It covers both the local fs and the s3fs sentinels so a typed
// request gets the same status wording as its local counterpart.
func fsStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots), errors.Is(err, s3fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested path is outside the allowed folders"
	case errors.Is(err, s3fs.ErrNotFound):
		return http.StatusNotFound, "path does not exist"
	default:
		return http.StatusBadRequest, "could not read the requested path"
	}
}

// createStatus maps a Mkdir failure to a status and message, reusing the
// containment rule but with create-oriented wording for the other cases.
func createStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots), errors.Is(err, s3fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested location is outside the allowed folders"
	case errors.Is(err, fs.ErrExists), errors.Is(err, s3fs.ErrExists):
		return http.StatusConflict, "a folder with that name already exists"
	case errors.Is(err, fs.ErrEmptyName), errors.Is(err, s3fs.ErrEmptyName):
		return http.StatusBadRequest, "a directory name is required"
	case errors.Is(err, fs.ErrInvalidName), errors.Is(err, s3fs.ErrInvalidName):
		return http.StatusBadRequest, "the directory name is not valid"
	default:
		return http.StatusBadRequest, "could not create the directory"
	}
}

type fsMkdirRequest struct {
	Parent pathref.PathRef `json:"parent"`
	Name   string          `json:"name"`
}

// serveFsMkdir creates a directory named `name` inside the typed `parent`
// reference, on the local or S3 filesystem. It returns 201 with the created
// path (absolute for local, key-relative for S3), or a typed error status.
func serveFsMkdir(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsMkdirRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'parent' and 'name' request fields are required")
		return
	}
	if !req.Parent.Valid() || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "the 'parent' and 'name' request fields are required")
		return
	}
	if !cfg.requireS3Root(w, req.Parent) {
		return
	}

	created := ""
	var err error
	if req.Parent.IsS3() {
		s3Roots, serr := cfg.s3Roots()
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "s3 roots are not available")
			return
		}
		err = s3fs.Mkdir(r.Context(), s3Roots, req.Parent.Virtual(), strings.TrimSpace(req.Name))
		parentRel := trimRefPath(req.Parent.Path)
		if parentRel == "" {
			created = strings.TrimSpace(req.Name)
		} else {
			created = parentRel + "/" + strings.TrimSpace(req.Name)
		}
	} else {
		roots := fs.NewRoots(pathsOf(cfg)...)
		err = fs.Mkdir(roots, req.Parent.Path, req.Name)
		created = filepath.Clean(filepath.Join(req.Parent.Path, strings.TrimSpace(req.Name)))
	}
	if err != nil {
		status, message := createStatus(err)
		writeError(w, status, message)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{"path": created})
}

// renameStatus maps a Rename failure to a status and message, reusing the
// containment rule but with rename-oriented wording for the other cases.
func renameStatus(err error) (int, string) {
	switch {
	case errors.Is(err, fs.ErrOutsideRoots), errors.Is(err, s3fs.ErrOutsideRoots):
		return http.StatusForbidden, "the requested location is outside the allowed folders"
	case errors.Is(err, fs.RenameExists), errors.Is(err, s3fs.RenameExists):
		return http.StatusConflict, "a file or folder with that name already exists"
	case errors.Is(err, fs.RenameEmptyName), errors.Is(err, s3fs.RenameEmptyName):
		return http.StatusBadRequest, "a rename name is required"
	case errors.Is(err, fs.RenameInvalidName), errors.Is(err, s3fs.RenameInvalidName):
		return http.StatusBadRequest, "the rename name is not valid"
	case errors.Is(err, fs.RenameNoPaths), errors.Is(err, s3fs.ErrNoPaths):
		return http.StatusBadRequest, "select one or more items to rename"
	default:
		return http.StatusBadRequest, "could not rename the selected item"
	}
}

type fsRenameRequest struct {
	Paths []pathref.PathRef `json:"paths"`
	Name  string            `json:"name"`
}

// serveFsRename renames the selected typed paths to `name` (the first to the
// exact name, the rest to "name (N)") on the local or S3 filesystem. Mixing
// local and S3 paths in one rename is rejected: a rename stays within one
// storage type. It returns 200 on success or a typed error status. Like
// mkdir, this is a synchronous single response, not a tracked task.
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
	if countKinds(req.Paths) > 1 {
		writeError(w, http.StatusBadRequest, "a rename must stay within one storage type")
		return
	}
	for _, ref := range req.Paths {
		if !cfg.requireS3Root(w, ref) {
			return
		}
	}

	rr := refResolver{local: func() *fs.Roots { return fs.NewRoots(pathsOf(cfg)...) }, s3: func() *s3fs.Roots { return cfg.S3 }}
	internals, err := rr.internals(req.Paths)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if hasAnyS3(req.Paths) {
		s3Roots, serr := cfg.s3Roots()
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "s3 roots are not available")
			return
		}
		err = s3fs.Rename(r.Context(), s3Roots, req.Name, internals)
	} else {
		roots := fs.NewRoots(pathsOf(cfg)...)
		err = fs.Rename(roots, req.Name, internals)
	}
	if err != nil {
		status, message := renameStatus(err)
		writeError(w, status, message)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// countKinds reports how many distinct storage kinds a reference list uses.
func countKinds(refs []pathref.PathRef) int {
	kinds := map[string]struct{}{}
	for _, ref := range refs {
		if ref.IsS3() {
			kinds[pathref.TypeS3] = struct{}{}
		} else {
			kinds[pathref.TypeLocal] = struct{}{}
		}
	}
	return len(kinds)
}

// fsInfoRequest is the JSON body of an information POST. It carries the list of
// typed selected paths (files and/or directories) to describe.
type fsInfoRequest struct {
	Paths []pathref.PathRef `json:"paths"`
}

// serveFsInfo computes the information dialog payload for each typed selected
// path, on the local or S3 filesystem. Paths that cannot be resolved (outside
// the roots, missing, unreadable) are skipped; the surviving FileInfo values
// are returned so the UI can aggregate them.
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
	for _, ref := range req.Paths {
		if !cfg.requireS3Root(w, ref) {
			return
		}
	}

	var s3Roots *s3fs.Roots
	if hasAnyS3(req.Paths) {
		var serr error
		s3Roots, serr = cfg.s3Roots()
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "s3 roots are not available")
			return
		}
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	items := make([]fs.FileInfo, 0, len(req.Paths))
	for _, ref := range req.Paths {
		var (
			info fs.FileInfo
			err  error
		)
		if ref.IsS3() {
			info, err = s3fs.Info(r.Context(), s3Roots, ref.Virtual())
			if err == nil {
				info = typeS3FileInfo(info)
			}
		} else {
			info, err = fs.Info(roots, ref.Path)
		}
		if err != nil {
			continue
		}
		items = append(items, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// fsValidatePathRequest is the JSON body for path validation.
type fsValidatePathRequest struct {
	Path pathref.PathRef `json:"path"`
}

// serveFsValidatePath validates that a typed path is within the configured
// roots (local allowed roots or S3 roots) and exists as a directory.
func serveFsValidatePath(w http.ResponseWriter, r *http.Request, cfg fsConfig) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFsRequestSize)
	var req fsValidatePathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if !req.Path.Valid() {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if !cfg.requireS3Root(w, req.Path) {
		return
	}

	if req.Path.IsS3() {
		s3Roots, serr := cfg.s3Roots()
		if serr != nil {
			writeError(w, http.StatusInternalServerError, "s3 roots are not available")
			return
		}
		root, key, err := s3Roots.Resolve(req.Path.Virtual())
		if err != nil {
			status, message := fsStatus(err)
			writeError(w, status, message)
			return
		}
		if key != "" {
			has, herr := root.HasChildren(r.Context(), key)
			if herr != nil {
				writeError(w, http.StatusInternalServerError, "could not read the requested path")
				return
			}
			marker, merr := root.Exists(r.Context(), key+"/")
			if merr != nil {
				writeError(w, http.StatusInternalServerError, "could not read the requested path")
				return
			}
			if !has && !marker {
				writeError(w, http.StatusNotFound, "path does not exist")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"valid": true, "path": trimRefPath(req.Path.Path)})
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	canonical, err := roots.Resolve(req.Path.Path)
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

// fsSaveRequest is the JSON body for saving a file. Saving is a local-root
// feature: an S3-typed path is rejected.
type fsSaveRequest struct {
	Path    pathref.PathRef `json:"path"`
	Content string          `json:"content"`
}

// fsArchiveInfoRequest is the JSON body for an archive info POST. Archive
// inspection is a local-root feature: an S3-typed path is rejected.
type fsArchiveInfoRequest struct {
	Path pathref.PathRef `json:"path"`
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
	if req.Path.Empty() {
		writeError(w, http.StatusBadRequest, "the 'path' request field is required")
		return
	}
	if req.Path.IsS3() {
		writeError(w, http.StatusBadRequest, "archive info is not supported on s3 roots")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	info, err := ops.ArchiveInfoResolve(roots, req.Path.Path)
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
	if req.Path.Empty() {
		writeError(w, http.StatusBadRequest, "the 'path' and 'content' request fields are required")
		return
	}
	if req.Path.IsS3() {
		writeError(w, http.StatusBadRequest, "saving is not supported on s3 roots")
		return
	}

	roots := fs.NewRoots(pathsOf(cfg)...)
	resolved, err := roots.Resolve(req.Path.Path)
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
