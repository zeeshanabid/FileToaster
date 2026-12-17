// Package filetoaster embeds the built SvelteKit frontend so the Go binary can
// serve the UI without any external files. Build the frontend first:
//
//	make build        # builds client/ and stages output into ./frontend-build
//	cd client && npm run build && cp -r frontend-build ./frontend-build
//
// which writes the static site to client/frontend-build; it is copied into
// ./frontend-build (the location referenced by the //go:embed directive below).
package filetoaster

import (
	"embed"
	"io/fs"
)

//go:embed all:frontend-build
var assetsFS embed.FS

// Assets exposes the embedded frontend as an fs.FS rooted at the build output.
var Assets fs.FS = mustSub(assetsFS, "frontend-build")

// Robots is the canonical robots.txt shipped with the server source. It is
// embedded directly into the binary — not read from the staged frontend build —
// so /robots.txt is served in every build path (`make build`, `make run`, and
// the Docker image). The frontend build is staged by a copy step that not every
// build performs (the Dockerfile omits it), so sourcing robots.txt from there
// would silently 404 in those builds; embedding the source file removes that
// dependency and keeps server/robots.txt the single source of truth.
//
//go:embed robots.txt
var Robots []byte

func mustSub(f embed.FS, name string) fs.FS {
	sub, err := fs.Sub(f, name)
	if err != nil {
		panic(err)
	}
	return sub
}
