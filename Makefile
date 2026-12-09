# FileToaster monorepo Makefile (single, self-contained).
#
# Layout:
#   server/  — Go backend (embeds the built frontend).
#   client/  — SvelteKit + TypeScript frontend.
#
# The Go binary embeds the built frontend. Because go:embed cannot reference
# paths outside its package, the client build output (client/frontend-build) is
# staged into server/frontend-build before the Go binary is compiled.

.PHONY: frontend build run test vet clean all version

# Make sure the Go toolchain (and npm) are reachable and avoid a toolchain
# re-download when invoking go from these recipes.
export PATH := /usr/local/go/bin:$(PATH)
export GOTOOLCHAIN := local

all: build

# Generate version.txt for frontend build (local dev: uses git describe or fallback)
# Set SKIP_VERSION=1 to skip generation (e.g., in CI where workflow sets version)
version:
ifeq ($(SKIP_VERSION),1)
	@echo "Skipping version generation (CI)"
else
	@if git describe --tags --always --dirty 2>/dev/null | grep -q '^v'; then \
		git describe --tags --always --dirty > client/version.txt; \
	else \
		echo "dev-$(shell git rev-parse --short HEAD 2>/dev/null || echo 'unknown')" > client/version.txt; \
	fi
	@echo "Version: $$(cat client/version.txt)"
endif

# Build the client (SvelteKit) static assets into client/frontend-build.
# Install npm dependencies first if node_modules is missing (e.g. a fresh
# clone), so `vite` and other local binaries are available.
frontend: version
	@if [ ! -d client/node_modules ]; then cd client && npm ci; fi
	cd client && npm run build

# Build the client, stage its output for embedding, and compile the binary.
build: frontend
	rm -rf server/frontend-build
	cp -r client/frontend-build server/frontend-build
	cp server/robots.txt server/frontend-build/robots.txt
	cd server && go build -o bin/server ./cmd/server

# Build the client and run the server.
run: frontend
	cd server && go run ./cmd/server

# Run the Go tests and the client unit tests (vitest) together.
test: test-client test-server

# Run the client unit tests (vitest).
deps-client:
	cd client && npm ci

test-client: deps-client
	cd client && npm test

# Stage the built client assets so the //go:embed directive resolves, then run
# the Go tests. The server packages embed the frontend, so they cannot compile
# without it — building it here keeps `make test` self-contained.
test-server: stage-frontend
	cd server && go test ./...

# Build the client and copy its output into server/frontend-build for embedding.
stage-frontend: frontend
	rm -rf server/frontend-build
	cp -r client/frontend-build server/frontend-build
	cp server/robots.txt server/frontend-build/robots.txt

# Vet the Go source.
vet:
	cd server && go vet ./...

# Remove all build artifacts.
clean:
	rm -rf server/bin
	rm -rf server/frontend-build
	rm -rf client/frontend-build
	rm -rf client/.svelte-kit
	rm -f client/version.txt
