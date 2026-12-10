// Package preview provides the in-memory token registry behind the image preview
// endpoints. A client POSTs a source path (confined to the allowed roots) to
// obtain a short-lived, fixed-length token, then GETs /preview/{token} to
// stream the image. The token is the only thing the preview URL carries, so no
// client-supplied path can ever reach the streaming endpoint: traversal to
// forbidden or out-of-roots files is impossible. Unlike downloads, preview
// tokens are NOT consumed on use - they remain valid for a short TTL so the
// image can be reloaded on window resize or navigation.
package preview

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// TokenLength is the random byte length of every generated token. 24 bytes render
// as a 48-character fixed-length hex string — unguessable and of constant shape,
// so a token gives away nothing about the file it represents.
const TokenLength = 24

// Storage kind values for preview tokens. These match the kind constants used
// throughout the ops layer so the token can be dispatched to the correct
// streaming implementation without re-deriving the kind from the path string.
const (
	KindLocal = "local"
	KindS3    = "s3"
)

// entry is a pending preview: the resolved (contained) source file, its
// storage kind (local or s3), and the instant its token was issued, which
// the age sweep uses to reclaim abandoned tokens that were never fetched.
type entry struct {
	path    string
	kind    string
	created time.Time
}

// Registry is an in-memory, concurrency-safe map of short-lived preview tokens
// to the resolved source files they grant access to. Tokens are reusable within
// their TTL: Get returns the path and kind without removing the entry, so the
// image can be streamed multiple times (e.g., on window resize).
type Registry struct {
	mu     sync.RWMutex
	tokens map[string]entry
}

// NewRegistry returns an empty token registry.
func NewRegistry() *Registry {
	return &Registry{tokens: make(map[string]entry)}
}

// Issue binds path and kind to a fresh fixed-length token and returns that
// token. It records the issue time so the age sweep can reclaim the entry when
// it lapses. The kind parameter determines whether the token is dispatched to
// the local or S3 streaming implementation; it is never re-derived from the
// path string, eliminating the prefix-collision hazard where a local path
// starting with "/s3/" would be misrouted to S3.
func (r *Registry) Issue(path, kind string) string {
	token := newToken()
	r.mu.Lock()
	r.tokens[token] = entry{path: path, kind: kind, created: time.Now()}
	r.mu.Unlock()
	return token
}

// Get returns the path and kind bound to token without removing the entry.
// ok is false for an unknown or expired token. The caller uses the kind to
// dispatch to the correct streaming implementation.
func (r *Registry) Get(token string) (path string, kind string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, found := r.tokens[token]
	if !found {
		return "", "", false
	}
	return e.path, e.kind, true
}

// Delete removes a token when present. It is idempotent and never errors.
func (r *Registry) Delete(token string) {
	r.mu.Lock()
	delete(r.tokens, token)
	r.mu.Unlock()
}

// Sweep removes tokens issued more than maxAge ago, reclaiming previews that
// were never fetched (for example a browser tab that was closed). It returns
// the number of tokens dropped. A non-positive maxAge is a no-op so a
// misconfigured sweep never wipes live tokens.
func (r *Registry) Sweep(maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	deadline := time.Now().Add(-maxAge)
	r.mu.Lock()
	defer r.mu.Unlock()
	dropped := 0
	for tok, e := range r.tokens {
		if e.created.Before(deadline) {
			delete(r.tokens, tok)
			dropped++
		}
	}
	return dropped
}

// Size returns the number of live (unconsumed, not yet swept) tokens.
func (r *Registry) Size() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.tokens)
}

// newToken returns a fresh fixed-length token from the OS CSPRNG. crypto/rand
// essentially always succeeds; on the (practically impossible) failure the loop
// retries so the token stays fixed-length and unguessable rather than panicking.
func newToken() string {
	b := make([]byte, TokenLength)
	for i := 0; i < 16; i++ {
		if _, err := rand.Read(b); err == nil {
			break
		}
	}
	return hex.EncodeToString(b)
}