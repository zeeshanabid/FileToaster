// Package pathref defines the typed path reference carried by FileToaster's
// API payloads. Every source and destination path in a request names its
// storage type explicitly ("local" or "s3") instead of relying on a path
// prefix, so routing never parses a magic prefix out of a path. A bare JSON
// string is also accepted and is treated as a local absolute path, keeping
// payloads from older clients working.
package pathref

import (
	"encoding/json"
	"errors"
	"strings"

	"filetoaster/internal/fs/s3fs"
)

// Storage types accepted in a reference's Type field. An empty or "local"
// Type denotes a local absolute path; "s3" denotes an object inside an S3
// root identified by Root.
const (
	TypeLocal = "local"
	TypeS3    = "s3"
)

// ErrUnknownRoot is returned when an S3 reference names a root that is not
// configured on the server.
var ErrUnknownRoot = errors.New("unknown s3 root")

// PathRef is one path in an API payload, tagged with the storage type it
// denotes.
type PathRef struct {
	// Type is the storage type: "", "local", or "s3".
	Type string `json:"type,omitempty"`
	// Path is an absolute local path (Type local) or an object key relative
	// to the root's configured prefix (Type s3).
	Path string `json:"path"`
	// Root is the S3 root name; required when Type is "s3".
	Root string `json:"root,omitempty"`
}

// UnmarshalJSON accepts either a bare string (a local absolute path) or an
// object with type/path/root fields. An omitted Type normalizes to "local".
func (p *PathRef) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal([]byte(trimmed), &s); err != nil {
			return err
		}
		p.Type, p.Path = TypeLocal, s
		return nil
	}
	type alias PathRef
	var a alias
	if err := json.Unmarshal([]byte(trimmed), &a); err != nil {
		return err
	}
	*p = PathRef(a)
	if strings.TrimSpace(p.Type) == "" {
		p.Type = TypeLocal
	}
	return nil
}

// IsS3 reports whether the reference denotes an object inside an S3 root.
func (p PathRef) IsS3() bool { return p.Type == TypeS3 }
// Empty reports whether the reference carries no path.
func (p PathRef) Empty() bool {
	return strings.TrimSpace(p.Path) == ""
}

// Valid reports whether the reference is fit to be used in a request: a local
// reference needs a non-empty Path, while an S3 reference needs a Root (its
// Path may be empty, denoting the root itself). Request guards use Valid
// rather than Empty so an S3 root can be listed, pasted into, or uploaded to.
func (p PathRef) Valid() bool {
	if p.IsS3() {
		return strings.TrimSpace(p.Root) != ""
	}
	return strings.TrimSpace(p.Path) != ""
}
// Virtual builds the server-internal S3 identifier for the reference:
// /__s3__/{root}/{key}. The identifier exists only inside the server; client
// payloads always carry typed references, never this form.
func (p PathRef) Virtual() string {
	key := strings.Trim(strings.TrimSpace(p.Path), "/")
	if key == "" {
		return s3fs.VirtualPrefix + p.Root
	}
	return s3fs.VirtualPrefix + p.Root + "/" + key
}

// SplitVirtual splits a server-internal S3 identifier into the root name and
// the key relative to the root's prefix. ok is false when v is not an S3
// identifier.
func SplitVirtual(v string) (root, rel string, ok bool) {
	if !strings.HasPrefix(v, s3fs.VirtualPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(v, s3fs.VirtualPrefix)
	name, key, found := strings.Cut(rest, "/")
	if name == "" {
		return "", "", false
	}
	if !found {
		return name, "", true
	}
	return name, key, true
}
