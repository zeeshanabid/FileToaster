package main

import (
	"net/http"

	"filetoaster"
)

// serveRobots serves the site's robots.txt, which blocks every crawler. The
// content is the canonical server/robots.txt embedded directly into the binary
// (filetoaster.Robots), so it is served in every build path — `make build`,
// `make run`, and the Docker image — without depending on the frontend-staging
// copy step that a build might omit. It is routed before the SPA catch-all so it
// is never shadowed by the shell.
func serveRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(filetoaster.Robots)
}