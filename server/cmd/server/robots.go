package main

import (
	"errors"
	"io/fs"
	"net/http"

	"filetoaster"
)

// serveRobots serves the site's robots.txt, which blocks every crawler. The
// content ships in the embedded frontend build (staged from server/robots.txt
// by the Makefile), so there is a single source of truth for the rules. It is
// served before the SPA catch-all so it is never shadowed by the shell.
func serveRobots(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(filetoaster.Assets, "robots.txt")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, http.StatusNotFound, "robots.txt is not available")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load robots.txt")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
