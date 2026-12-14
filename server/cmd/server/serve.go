package main

import (
	"context"
	"errors"
	"filetoaster"
	iofs "io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"filetoaster/internal/auth"
	"filetoaster/internal/config"
	"filetoaster/internal/download"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/preview"
	"filetoaster/internal/protocol"
	"filetoaster/internal/service"
	"filetoaster/internal/upload"
)

// router bundles the production HTTP mux with the task engine and the background
// sweep handles started alongside it. startServer owns the listener and the
// shutdown sequence; tests build the exact production routing through
// buildRouter without binding a port.
type router struct {
	mux             *http.ServeMux
	taskService     *service.Service
	uploadCleanup   uploadCleanup
	downloadCleanup downloadCleanup
	previewCleanup  previewCleanup
}

// buildRouter wires every route of the application onto a fresh mux, reclaims
// stale upload staging left by a previous run, and starts the background
// upload/download/preview sweeps; the returned handles stop them at shutdown.
//
// Routing:
//   - POST /api/auth/login, POST /api/auth/logout: public auth endpoints
//     reachable without a cookie, so a client can obtain (and clear) a session.
//   - GET  /api/auth/status : self-guarded session-hydration endpoint (the
//     handler itself answers 401 without a valid cookie).
//   - POST /api/auth/change-password: requires a valid session cookie (wrapped in
//     auth.Middleware). An unauthenticated caller must never be able to rotate
//     the admin password.
//   - POST /api/fs/roots, POST /api/fs : authenticated directory-listing
//     endpoints (wrapped in auth.Middleware); the listing path is read from the
//     JSON request body.
//   - POST /api/fs/mkdir : authenticated directory-creation endpoint (wrapped in
//     auth.Middleware); the parent directory and new name are read from the JSON
//     request body.
//   - POST /api/fs/info : authenticated information endpoint (wrapped in
//     auth.Middleware); the selected paths are read from the JSON request body
//     and their recursive size/file/dir counts and permissions are returned.
//   - POST /api/fs/rename : authenticated synchronous rename endpoint (wrapped
//     in auth.Middleware); the selected paths and a new name are read from the
//     JSON request body. The first path is renamed to the exact name and the
//     rest to "name (N)"; a clash aborts with 409 without touching anything.
//   - POST /api/copy, POST /api/move, POST /api/delete, POST /api/compress, POST /api/decompress : authenticated task
//     endpoints (wrapped in auth.Middleware); copy/move read `paths` and a
//     `dest` from the body and move overwrites any same-named item at the
//     destination; delete reads only `paths`; compress reads `paths` and a
//     `format` (zip, targz, tar) and writes a single archive in place; decompress
//     reads `paths` and an `into` (extract here or into a sibling folder) and
//     extracts a single zip/tar/tar.gz archive read-only.
//   - GET  /api/config : authenticated upload sizing and preview-extension
//     config (wrapped in auth.Middleware). The SPA loads it only after a
//     successful login, so application data never reaches an unauthenticated
//     client.
//   - everything else : the embedded SvelteKit SPA, served publicly so the login
//     screen can load before any cookie exists. The SPA shell itself must stay
//     public.
func buildRouter(cfg *config.Config, guard *auth.Guard, logger *slog.Logger) *router {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", guard.ServeLogin)
	mux.HandleFunc("POST /api/auth/logout", guard.ServeLogout)
	// Password changes require an authenticated session: the handler still
	// verifies the current password, but the route itself must not be reachable
	// by an unauthenticated caller (otherwise a known current password alone is
	// enough to take over the admin account).
	mux.Handle("POST /api/auth/change-password", guard.Middleware(http.HandlerFunc(guard.ServeChangePassword)))
	mux.HandleFunc("GET /api/auth/status", guard.ServeStatus)

	// Health check endpoint (public, no auth) for Docker/load balancers.
	// Returns minimal JSON with only service status.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Directory listing endpoints. They require a valid session cookie (the SPA
	// shell and the auth routes stay public so the login screen can load before
	// any cookie exists); the fs package confines every request to the configured
	// allowed roots. The listing path is read from the JSON request body (POST),
	// not the URL, so it is not subject to URL length limits.
	fsCfg := newFSConfig(cfg)
	mux.Handle("POST /api/fs/roots", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRoots(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsList(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs/mkdir", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsMkdir(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs/rename", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsRename(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs/info", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsInfo(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs/validate-path", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsValidatePath(w, r, fsCfg)
	})))
	mux.Handle("POST /api/fs/save", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsSave(w, r, fsCfg)
	})))
	// Archive info: returns details about an archive file (zip, tar, tar.gz)
	// including root-level file/folder list, counts, and sizes.
	mux.Handle("POST /api/fs/archive-info", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFsArchiveInfo(w, r, fsCfg)
	})))

	// Single-file download (tokenized): POST /api/downloads confines the selected
	// path to the allowed roots, issues a one-time fixed-length token, and returns
	// it; GET /downloads/{token} streams the file and consumes the token. Both are
	// authenticated like the fs endpoints, and the streaming URL carries only the
	// token, so no client path can reach it (traversal is impossible).
	downloadCfg := newDownloadConfig(func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }, download.NewRegistry(), cfg.DownloadBufferSizeBytes())
	mux.Handle("POST /api/downloads", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveDownloads(w, r, downloadCfg)
	})))
	mux.Handle("GET /downloads/{token}", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveDownloadToken(w, r, downloadCfg)
	})))
	downloadCleanup := startDownloadCleanup(downloadCfg.registry, downloadStaleAfter, downloadSweepInterval)

	// File preview (tokenized): POST /api/preview confines the selected file
	// (image, video, or text) to the allowed roots or an S3 root, issues a
	// fixed-length token, and returns it; GET /preview/{token} streams the file
	// with Range support. Both are authenticated like the fs endpoints, and the
	// streaming URL carries only the token, so no client path can reach it
	// (traversal is impossible). Tokens are reusable within their TTL.
	previewCfg := newPreviewConfig(
		func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) },
		func() *s3fs.Roots { return fsCfg.S3 },
		preview.NewRegistry(),
	)
	mux.Handle("POST /api/preview", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		servePreview(w, r, previewCfg)
	})))
	mux.Handle("GET /preview/{token}", guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		servePreviewToken(w, r, previewCfg)
	})))
	previewCleanup := startPreviewCleanup(previewCfg.registry, previewStaleAfter, previewSweepInterval)

	// Task engine. The pool runs at most cfg.MaxParallelTasks tasks at once;
	// overflow queues. Copy is the first operation; more register the same way.
	// The task routes (copy, task snapshot/list, cancel, SSE progress) are all
	// authenticated like the fs endpoints.
	roots := func() *fs.Roots { return fs.NewRoots(pathsOf(fsCfg)...) }
	// s3roots exposes the configured S3-compatible roots to the task ops and
	// the upload handlers; it is nil when no S3 roots are configured.
	s3roots := func() *s3fs.Roots { return fsCfg.S3 }
	// Generate a unique instance ID for this server run to ensure task IDs are
	// globally unique across restarts (prevents cleared-task localStorage collision).
	instanceID := time.Now().UTC().Format("20060102T150405.000000000Z")
	logger.Info("server instance ID", "instance_id", instanceID)
	taskService := service.NewService(cfg.MaxParallelTasks, logger, instanceID)
	registerCopyOp(taskService, roots, s3roots, cfg)
	registerMoveOp(taskService, roots, s3roots, cfg)
	registerDeleteOp(taskService, roots, s3roots)
	registerCompressOp(taskService, roots, s3roots, cfg)
	registerDecompressOp(taskService, roots, s3roots, cfg)
	registerTruncateOp(taskService, roots, cfg)
	registerSearchOp(taskService, roots, s3roots, cfg)
	registerUploadOp(taskService, roots, s3roots, cfg)
	// In-memory upload session registry: chunks stage here (under tmp_dir) while
	// a client uploads, then a tracked finalize op copies staging into the target.
	sessions := upload.NewRegistry()
	taskSrv := protocol.NewServer(taskService, logger,
		protocol.WithUploadStaging(cfg.TMPDir, sessions, roots),
		protocol.WithUploadS3Roots(s3roots),
		protocol.WithUploadSizing(cfg.UploadChunkSizeBytes(), cfg.UploadMaxConcurrentChunks),
		protocol.WithPreviewExtensions(PreviewTextExtensions(), PreviewImageExtensions(), PreviewVideoExtensions()),
		protocol.WithTheme(cfg.Theme),
		protocol.WithConfigFilePath(cfg.SourcePath),
	)
	mux.Handle("POST /api/copy", guard.Middleware(http.HandlerFunc(taskSrv.ServeCopy)))
	mux.Handle("POST /api/move", guard.Middleware(http.HandlerFunc(taskSrv.ServeMove)))
	mux.Handle("POST /api/delete", guard.Middleware(http.HandlerFunc(taskSrv.ServeDelete)))
	mux.Handle("POST /api/compress", guard.Middleware(http.HandlerFunc(taskSrv.ServeCompress)))
	mux.Handle("POST /api/decompress", guard.Middleware(http.HandlerFunc(taskSrv.ServeDecompress)))
	mux.Handle("POST /api/truncate", guard.Middleware(http.HandlerFunc(taskSrv.ServeTruncate)))
	// Recursive search: a tracked task that streams each match over the SSE
	// stream as a "search-result" event while it scans.
	mux.Handle("POST /api/search", guard.Middleware(http.HandlerFunc(taskSrv.ServeSearch)))
	// Upload (chunked + resumable): create a session, ingest per-chunk PUTs, read
	// resume status, and cancel (keeping chunks). The finalize is a tracked op.
	mux.Handle("POST /api/uploads", guard.Middleware(http.HandlerFunc(taskSrv.ServeCreateUpload)))
	mux.Handle("PUT /api/uploads/{id}/chunk", guard.Middleware(http.HandlerFunc(taskSrv.ServeUploadChunk)))
	mux.Handle("GET /api/uploads/{id}", guard.Middleware(http.HandlerFunc(taskSrv.ServeUploadStatus)))
	mux.Handle("DELETE /api/uploads/{id}", guard.Middleware(http.HandlerFunc(taskSrv.ServeUploadCancel)))
	mux.Handle("POST /api/uploads/{id}/resume", guard.Middleware(http.HandlerFunc(taskSrv.ServeUploadResume)))
	// Upload sizing the client should use (chunk size + max concurrent chunks).
	// Auth-gated: the SPA reads it only after a successful login, so the
	// application's configuration data is never disclosed to an unauthenticated
	// client.
	mux.Handle("GET /api/config", guard.Middleware(http.HandlerFunc(taskSrv.ServeConfig)))
	// Theme config update endpoint.
	mux.Handle("POST /api/config/theme", guard.Middleware(http.HandlerFunc(taskSrv.ServeUpdateTheme)))
	mux.Handle("GET /api/tasks", guard.Middleware(http.HandlerFunc(taskSrv.ServeTasksList)))
	mux.Handle("POST /api/tasks/clear", guard.Middleware(http.HandlerFunc(taskSrv.ServeClearTasks)))
	mux.Handle("GET /api/tasks/{id}", guard.Middleware(http.HandlerFunc(taskSrv.ServeTask)))
	mux.Handle("POST /api/tasks/{id}/cancel", guard.Middleware(http.HandlerFunc(taskSrv.ServeCancel)))
	mux.Handle("GET /api/events", guard.Middleware(http.HandlerFunc(taskSrv.ServeEvents)))

	// robots.txt blocks every crawler from the site. It is served before the SPA
	// catch-all (a more specific pattern wins, but this makes the intent explicit).
	mux.HandleFunc("GET /robots.txt", serveRobots)

	files := http.FileServer(http.FS(filetoaster.Assets))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Serve the SPA entry page with the configured theme baked into the
		// <html> tag (data-theme="..."). The theme's CSS variables are selected
		// by that attribute in app.css, so the browser paints the theme from the
		// config file on the very first frame — no flash of the default theme
		// while the client waits for /api/config to resolve.
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			serveIndexWithTheme(w, taskSrv.CurrentTheme())
			return
		}
		files.ServeHTTP(w, r)
	})

	// Startup reclaim: remove staging dirs left behind by a previous run. Sessions
	// are in-memory and gone after a restart, so anything still on disk would be an
	// orphan; a fresh process must never conflict with a now-invalid task id.
	if removed, rerr := upload.ReclaimAll(cfg.TMPDir, sessions.Delete); rerr != nil {
		logger.Error("startup upload reclaim failed", "error", rerr.Error())
	} else if removed > 0 {
		logger.Info("reclaimed stale upload staging on startup", "dirs", removed)
	}
	// Background age sweep for abandoned/cancelled uploads. It is a standalone
	// goroutine (never a tracked task) and is stopped on shutdown below.
	cleanup := startUploadCleanup(cfg.TMPDir, cfg.UploadStaleAfterDuration(), cfg.UploadSweepIntervalDuration(), sessions.Delete, logger)

	return &router{
		mux:             mux,
		taskService:     taskService,
		uploadCleanup:   cleanup,
		downloadCleanup: downloadCleanup,
		previewCleanup:  previewCleanup,
	}
}

// startServer serves the embedded frontend on cfg.Addr and blocks until the
// process receives SIGINT or SIGTERM, then shuts down gracefully. See
// buildRouter for the routing table; every data route is wrapped in
// auth.Middleware, while the login/logout endpoints, the health check, and the
// SPA shell stay public.
func startServer(cfg *config.Config, guard *auth.Guard, logger *slog.Logger) error {
	rt := buildRouter(cfg, guard, logger)

	srv := &http.Server{
		Addr:    cfg.Addr,
		Handler: rt.mux,
	}

	go func() {
		logger.Info("serving FileToaster UI", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err.Error())
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Info("shutdown signal received; stopping server")
	// Drain running tasks first so their final progress reaches subscribed
	// clients, then stop accepting HTTP connections (which closes the SSE
	// streams). The pool keeps existing operations running for up to the
	// configured shutdown timeout before cancelling them and returning.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Duration(cfg.ShutdownTimeout)*time.Second)
	defer shutdownCancel()
	rt.taskService.Shutdown(shutdownCtx)
	// Stop the upload age sweep and wait for its scan to finish (never abrupt),
	// then stop the HTTP server once the task pool has drained.
	rt.uploadCleanup.cancel()
	<-rt.uploadCleanup.done
	// Stop the download token sweep and wait for its final scan to finish.
	rt.downloadCleanup.cancel()
	<-rt.downloadCleanup.done
	// Stop the preview token sweep and wait for its final scan to finish.
	rt.previewCleanup.cancel()
	<-rt.previewCleanup.done
	// Stop the HTTP server once the task pool has drained (or been force-cancelled).
	httpCtx, httpCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer httpCancel()
	if err := srv.Shutdown(httpCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err.Error())
		return err
	}
	logger.Info("server stopped")
	return nil
}

// existingDataTheme matches a data-theme attribute (with optional leading
// whitespace) so it can be stripped before re-injection, keeping the injection
// idempotent even if the built page ever carries one.
var existingDataTheme = regexp.MustCompile(`\s*data-theme="[^"]*"`)

// serveIndexWithTheme serves the embedded SPA entry page with the active theme
// injected into the <html> tag as a data-theme attribute. The theme's CSS
// variables live in app.css under [data-theme="..."] selectors, so the browser
// paints the configured theme on the first frame instead of flashing the
// default until the client-side config fetch resolves.
func serveIndexWithTheme(w http.ResponseWriter, theme string) {
	data, err := iofs.ReadFile(filetoaster.Assets, "index.html")
	if err != nil {
		http.Error(w, "frontend assets not available", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The page varies with the configured theme, so it must not be served stale
	// across theme changes.
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(injectThemeAttribute(string(data), theme)))
}

// injectThemeAttribute sets data-theme="<theme>" on the root <html> tag,
// replacing any existing value so repeated injection never doubles the
// attribute. If no <html> tag is present the input is returned unchanged.
func injectThemeAttribute(html, theme string) string {
	html = existingDataTheme.ReplaceAllString(html, "")
	const open = "<html"
	i := strings.Index(html, open)
	if i < 0 {
		return html
	}
	return html[:i+len(open)] + ` data-theme="` + theme + `"` + html[i+len(open):]
}
