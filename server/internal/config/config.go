// Package config loads FileToaster's runtime settings from a YAML file with
// environment-variable overrides, then validates them. Config is loaded once at
// startup and is not mutated at runtime; any on-disk change requires a restart.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"filetoaster/internal/auth"

	"gopkg.in/yaml.v3"
)

// AllowedPath is a single directory the server may serve. It is rendered on the
// frontend as one folder icon: Name is the label shown on the icon, and Path is
// the directory opened when the icon is clicked.
//
// Exactly one source must identify the directory:
//   - Path: an absolute path to an existing directory.
//   - Env:  the name of an environment variable whose value is a single
//     absolute directory path.
//
// At least one of Path or Env must be set. If both are set, Path takes
// precedence. Name is mandatory.
type AllowedPath struct {
	// Name is the label shown on the folder icon. Mandatory.
	Name string `yaml:"name"`
	// Path is an absolute directory path. Optional; ignored when Env is set and
	// takes precedence over Env when both are provided.
	Path string `yaml:"path"`
	// Env is an environment variable whose value is resolved to an absolute
	// directory path. Optional; used only when Path is empty.
	Env string `yaml:"env"`
}

// S3CompatibleRoot is a single S3-compatible storage root (AWS S3, MinIO,
// DigitalOcean Spaces, Wasabi, Backblaze B2, etc.) the server may serve
// alongside local allowed_paths roots. It is rendered on the frontend as one
// folder icon with an S3 marker: Name is the label shown, and the root serves
// objects under Bucket (optionally restricted to Prefix).
//
// Credentials come from exactly one source per key:
//   - AccessKey + SecretKey: literal values in the config file.
//   - AccessKeyVar + SecretKeyVar: names of environment variables holding the
//     values. The variables must exist and be non-empty at startup; they are
//     resolved into AccessKey/SecretKey and the *Var fields are cleared.
//
// At least one of AccessKey or AccessKeyVar must be set, and exactly one per
// key (not both, not neither). Same for SecretKey/SecretKeyVar.
type S3CompatibleRoot struct {
	// Name is the label shown on the folder icon. Mandatory, and must be
	// unique across local and S3 roots.
	Name string `yaml:"name"`
	// Bucket is the S3 bucket name. Mandatory.
	Bucket string `yaml:"bucket"`
	// Endpoint is an optional custom S3-compatible endpoint URL (e.g.
	// "https://nyc3.digitaloceanspaces.com" or "http://minio:9000"). Empty
	// means the default AWS S3 endpoint.
	Endpoint string `yaml:"endpoint,omitempty"`
	// Region is the optional bucket region (e.g. "us-east-1").
	Region string `yaml:"region,omitempty"`
	// AccessKey is the literal S3 access key ID. Mutually exclusive with
	// AccessKeyVar.
	AccessKey string `yaml:"access_key,omitempty"`
	// AccessKeyVar names an environment variable holding the access key ID.
	// Mutually exclusive with AccessKey; resolved and cleared at startup.
	AccessKeyVar string `yaml:"access_key_var,omitempty"`
	// SecretKey is the literal S3 secret access key. Mutually exclusive with
	// SecretKeyVar.
	SecretKey string `yaml:"secret_key,omitempty"`
	// SecretKeyVar names an environment variable holding the secret access
	// key. Mutually exclusive with SecretKey; resolved and cleared at startup.
	SecretKeyVar string `yaml:"secret_key_var,omitempty"`
	// Prefix is an optional object-key prefix so the root serves only a
	// subdirectory of the bucket (e.g. "production/"). May be empty.
	Prefix string `yaml:"prefix,omitempty"`
}

// Config holds all runtime settings.
type Config struct {
	// Addr is the TCP address the HTTP server binds to.
	Addr string `yaml:"addr"`
	// AllowedPaths are the directories the server may serve. Every file
	// operation must stay within one of these roots. Each entry carries a
	// display Name and the directory itself, supplied as an absolute Path or
	// resolved from an Env variable. See AllowedPath for the rules.
	AllowedPaths []AllowedPath `yaml:"allowed_paths"`
	// S3CompatibleRoots are the S3-compatible storage roots served alongside
	// the local AllowedPaths. Every file operation must stay within one of
	// these roots or a local root. See S3CompatibleRoot for the rules.
	S3CompatibleRoots []S3CompatibleRoot `yaml:"s3_compatible_roots,omitempty"`
	// MaxParallelTasks bounds the task worker pool. Overflow waits in a queue.
	MaxParallelTasks int `yaml:"max_parallel_tasks"`
	// ShutdownTimeout bounds graceful shutdown, in seconds: how long the pool
	// keeps running while existing operations finish after a shutdown signal
	// before it forcibly cancels them and the server exits. 0 disables the drain
	// and cancels running tasks immediately. Defaults to 30.
	ShutdownTimeout int `yaml:"shutdown_timeout_seconds"`
	// GOMAXPROCS pins runtime.GOMAXPROCS. 0 means use the Go runtime default.
	GOMAXPROCS int `yaml:"gomaxprocs"`
	// TMPDir stages uploads. It is intentionally outside AllowedPaths. It
	// defaults to <home>/.filetoaster/tmp_uploads, which is created on start if
	// absent; a value set in the config or via FILETOASTER_TMP_DIR is never
	// auto-created and must already exist (enforced at startup).
	TMPDir string `yaml:"tmp_dir"`
	// UploadStaleAfter is how many hours a staged upload dir is tolerated before
	// the background sweep removes it (and its in-memory session). Must be at
	// least 1 hour; 0 or negative makes the sweep remove every staged upload at
	// once, which defeats resume.
	UploadStaleAfter int `yaml:"upload_stale_after"`
	// UploadSweepInterval is how often the background sweep runs, in hours.
	UploadSweepInterval int `yaml:"upload_sweep_interval"`
	// UploadChunkSize is the fixed per-file chunk size in MB (integer 1-1000)
	// the server advertises for chunked uploads. The client slices every file with
	// this value and re-sends only missing chunks, so the client and server must agree;
	// the client reads it from GET /api/config. Must be between 1 and 1000.
	UploadChunkSize int `yaml:"upload_chunk_size"`
	// UploadMaxConcurrentChunks bounds how many chunks a client uploads at once,
	// across every file and every active session (a global limit, not per file).
	// It caps the number of simultaneous upload requests the browser opens, which
	// avoids resource-exhaustion failures (net::ERR_INSUFFICIENT_RESOURCES) when
	// uploading large files. Must be at least 1.
	UploadMaxConcurrentChunks int `yaml:"upload_max_concurrent_chunks"`
	// SessionSecret signs the session cookie. Required.
	SessionSecret string `yaml:"session_secret"`
	// AdminUser is the admin username accepted at login. Empty falls back to
	// auth.DefaultUser ("admin").
	AdminUser string `yaml:"admin_user"`
	// AdminPasswordHash is an Argon2id hash of the admin password. An empty
	// value means the default admin password (auth.DefaultPassword) is used.
	// FILETOASTER_ADMIN_PASSWORD (env) always takes precedence over this field.
	AdminPasswordHash string `yaml:"admin_password_hash"`

	// CopyBufferSize is the per-file copy buffer size in MB (integer 1-1000). Default 8.
	CopyBufferSize int `yaml:"copy_buffer_size"`
	// MoveBufferSize is the per-file move buffer size in MB (integer 1-1000). Default 8.
	MoveBufferSize int `yaml:"move_buffer_size"`
	// CompressBufferSize is the per-file compress buffer size in MB (integer 1-1000). Default 8.
	CompressBufferSize int `yaml:"compress_buffer_size"`
	// DecompressBufferSize is the per-file decompress buffer size in MB (integer 1-1000). Default 8.
	DecompressBufferSize int `yaml:"decompress_buffer_size"`
	// FinalizeBufferSize is the per-file finalize buffer size in MB (integer 1-1000). Default 8.
	FinalizeBufferSize int `yaml:"finalize_buffer_size"`
	// DownloadBufferSize is the per-file download buffer size in MB (integer 1-1000). Default 8.
	DownloadBufferSize int `yaml:"download_buffer_size"`

	// SearchParallelWorkers bounds the number of parallel workers for a single
	// search operation. Each worker processes directories from a shared FIFO queue.
	// Default 1 (sequential). Must be at least 1.
	SearchParallelWorkers int `yaml:"search_parallel_workers"`

	// Debug enables debug-level logging when true. Defaults to info logging.
	Debug bool `yaml:"debug"`

	// CookieSecure sets the Secure flag on the session cookie. When true the
	// cookie is only sent over HTTPS. Defaults to false for local HTTP
	// development; set to true in production behind TLS.
	CookieSecure bool `yaml:"cookie_secure"`

	// SessionTTLHours is the session time-to-live in hours. Defaults to 720 (30 days).
	SessionTTLHours int `yaml:"session_ttl_hours"`

	// Theme is the UI theme name. Defaults to "indigo".
	Theme string `yaml:"theme"`

	// SourcePath records the file this config was loaded from.
	SourcePath string `yaml:"-"`

	// Internal byte-size values (computed from MB config values)
	uploadChunkSizeBytes      int64
	copyBufferSizeBytes       int64
	moveBufferSizeBytes       int64
	compressBufferSizeBytes   int64
	decompressBufferSizeBytes int64
	finalizeBufferSizeBytes   int64
	downloadBufferSizeBytes   int64
}

// EnsureTmpDirMode is the permission used when the server creates its built-in
// default upload staging directory: owner read/write/execute only, so a local
// non-owner process cannot list, read, or write staged uploads.
const EnsureTmpDirMode = 0o700

// SecureModes holds the permission bits the server requires for its sensitive
// on-disk state. The config file holds the session secret and admin hash and is
// owner read/write only; group and other must have no access.
const (
	// ConfigFileMode is the required permission for the config file.
	ConfigFileMode = 0o600
	// TmpDirMode is the required permission for the upload staging directory.
	TmpDirMode = 0o700
)

// DefaultConfig returns settings filled with documented defaults.
func DefaultConfig() *Config {
	cfg := &Config{
		Addr:                      ":8080",
		MaxParallelTasks:          4,
		ShutdownTimeout:           30,
		GOMAXPROCS:                0,
		TMPDir:                    defaultTmpDir(),
		UploadStaleAfter:          24,
		UploadSweepInterval:       1,
		UploadChunkSize:           4, // 4 MB
		UploadMaxConcurrentChunks: 4,
		CopyBufferSize:            8, // 8 MB
		MoveBufferSize:            8, // 8 MB
		CompressBufferSize:        8, // 8 MB
		DecompressBufferSize:      8, // 8 MB
		FinalizeBufferSize:        8, // 8 MB
		DownloadBufferSize:        8, // 8 MB
		SearchParallelWorkers:     1, // 1 = sequential (default)
		CookieSecure:              false,
		SessionTTLHours:           720, // 30 days
		Theme:                     "indigo",
	}
	cfg.computeByteSizes()
	return cfg
}

// defaultTmpDir is the built-in upload staging directory: <home>/.filetoaster/tmp_uploads.
// It is only used when the operator does not set tmp_dir in the config or via the
// FILETOASTER_TMP_DIR env var; that default location is auto-created on start if
// absent, unlike a user-provided tmp_dir which must already exist.
func defaultTmpDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "filetoaster-uploads")
	}
	return filepath.Join(home, ".filetoaster", "tmp_uploads")
}

// computeByteSizes converts MB config values to byte sizes for internal use.
func (c *Config) computeByteSizes() {
	c.uploadChunkSizeBytes = int64(c.UploadChunkSize) * 1024 * 1024
	c.copyBufferSizeBytes = int64(c.CopyBufferSize) * 1024 * 1024
	c.moveBufferSizeBytes = int64(c.MoveBufferSize) * 1024 * 1024
	c.compressBufferSizeBytes = int64(c.CompressBufferSize) * 1024 * 1024
	c.decompressBufferSizeBytes = int64(c.DecompressBufferSize) * 1024 * 1024
	c.finalizeBufferSizeBytes = int64(c.FinalizeBufferSize) * 1024 * 1024
	c.downloadBufferSizeBytes = int64(c.DownloadBufferSize) * 1024 * 1024
}

// UploadChunkSizeBytes returns the upload chunk size in bytes.
func (c *Config) UploadChunkSizeBytes() int64 {
	return c.uploadChunkSizeBytes
}

// CopyBufferSizeBytes returns the copy buffer size in bytes.
func (c *Config) CopyBufferSizeBytes() int64 {
	return c.copyBufferSizeBytes
}

// MoveBufferSizeBytes returns the move buffer size in bytes.
func (c *Config) MoveBufferSizeBytes() int64 {
	return c.moveBufferSizeBytes
}

// CompressBufferSizeBytes returns the compress buffer size in bytes.
func (c *Config) CompressBufferSizeBytes() int64 {
	return c.compressBufferSizeBytes
}

// DecompressBufferSizeBytes returns the decompress buffer size in bytes.
func (c *Config) DecompressBufferSizeBytes() int64 {
	return c.decompressBufferSizeBytes
}

// FinalizeBufferSizeBytes returns the finalize buffer size in bytes.
func (c *Config) FinalizeBufferSizeBytes() int64 {
	return c.finalizeBufferSizeBytes
}

// DownloadBufferSizeBytes returns the download buffer size in bytes.
func (c *Config) DownloadBufferSizeBytes() int64 {
	return c.downloadBufferSizeBytes
}

// ResolveConfigPath returns the config file to use and whether it was created.
// Precedence when no explicit path is given:
//  1. FILETOASTER_CONFIG environment variable
//  2. ./config.yaml in the current working directory
//  3. ~/.filetoaster/config.yaml in the home directory
//
// When none of those exist, a default config is written to
// ~/.filetoaster/config.yaml and (thatPath, true, nil) is returned. When an
// explicit path is given it must already exist; a missing explicit path is an
// error and nothing is created.
func ResolveConfigPath(explicit string) (string, bool, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit, false, nil
		}
		return "", false, fmt.Errorf("--config-file %q does not exist", explicit)
	}

	if env := os.Getenv("FILETOASTER_CONFIG"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env, false, nil
		}
	}

	wd, err := os.Getwd()
	if err != nil {
		return "", false, fmt.Errorf("could not determine current working directory: %w", err)
	}
	if _, err := os.Stat(filepath.Join(wd, "config.yaml")); err == nil {
		return filepath.Join(wd, "config.yaml"), false, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, fmt.Errorf("could not locate home directory; set FILETOASTER_CONFIG or pass --config-file: %w", err)
	}
	homeCfg := filepath.Join(home, ".filetoaster", "config.yaml")
	if _, err := os.Stat(homeCfg); err == nil {
		return homeCfg, false, nil
	}

	// Nothing found: bootstrap a default config in the home directory.
	if _, err := WriteDefaultConfig(homeCfg); err != nil {
		return "", false, fmt.Errorf("no config file found and could not create one at %q: %w", homeCfg, err)
	}
	return homeCfg, true, nil
}

// WriteDefaultConfig writes a default config to path with a generated session
// secret, a default served root at the user's home directory (name: "Home"),
// and the default admin credentials (admin / hashed "admin"). It returns the
// path written.
func WriteDefaultConfig(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	tmpDir := defaultTmpDir()
	secret, err := generateSecret()
	if err != nil {
		return "", fmt.Errorf("generate session secret: %w", err)
	}
	adminHash, err := auth.HashPassword(auth.DefaultPassword)
	if err != nil {
		return "", fmt.Errorf("hash default admin password: %w", err)
	}
	content := fmt.Sprintf(`# FileToaster configuration (auto-created on first run).
# The server reads this file once at startup. Edit as needed and restart.
addr: ":8080"
# Directories the server serves. Each entry has a display name and either an
# absolute path or an env var name (resolved to a single absolute directory).
allowed_paths:
  - name: Home
    path: %s
# S3-compatible storage roots served alongside the local roots. Each entry
# needs a unique name, a bucket, and credentials from exactly one source per
# key (access_key or access_key_var, secret_key or secret_key_var).
# s3_compatible_roots:
#   - name: "My S3 Bucket"
#     bucket: "my-bucket"
#     endpoint: "https://s3.amazonaws.com"
#     region: "us-east-1"
#     access_key_var: "MY_ACCESS_KEY_VAR"
#     secret_key_var: "MY_SECRET_VAR"
#     prefix: "optional/prefix/path"
max_parallel_tasks: 4
# Graceful shutdown: seconds to let running operations finish after a shutdown
# signal before forcibly cancelling them and exiting the server (0 = immediate).
shutdown_timeout_seconds: 30
# Set to true to enable debug logging (defaults to info).
debug: false
# Set GOMAXPROCS to this value. 0 (the default) leaves it to the Go runtime.
gomaxprocs: 0
tmp_dir: %s
# How many hours a staged upload is tolerated before the background sweep
# removes its staging dir and session. Must be at least 1 hour; 0 or negative
# makes the sweep remove every staged upload at once (defeating resume).
# Default 24.
upload_stale_after: 24
# How often the background upload sweep runs, in hours. Default 1.
upload_sweep_interval: 1
# Fixed size, in MB (integer 1-1000), of each per-file upload chunk. The client slices files
# with this value and re-sends only missing chunks, so the client and server
# must agree (the client reads it from GET /api/config). Default 4 MB.
upload_chunk_size: 4
# Maximum number of upload chunks sent at once, across every file and session
# (a global limit, not per file). Caps simultaneous upload requests in the
# browser to avoid resource-exhaustion failures when uploading large files.
# Default 4.
upload_max_concurrent_chunks: 4
# Per-file copy buffer size in MB (integer 1-1000). Default 8 MB.
copy_buffer_size: 8
# Per-file move buffer size in MB (integer 1-1000). Default 8 MB.
move_buffer_size: 8
# Per-file compress buffer size in MB (integer 1-1000). Default 8 MB.
compress_buffer_size: 8
# Per-file decompress buffer size in MB (integer 1-1000). Default 8 MB.
decompress_buffer_size: 8
# Per-file finalize buffer size in MB (integer 1-1000). Default 8 MB.
finalize_buffer_size: 8
# Per-file download buffer size in MB (integer 1-1000). Default 8 MB.
download_buffer_size: 8
# Number of parallel workers for a single search operation. Each worker
# processes directories from a shared FIFO queue. Default 1 (sequential).
# Must be at least 1.
search_parallel_workers: 1
# Session time-to-live in hours. Default 720 (30 days).
session_ttl_hours: 720
# Set the Secure flag on the session cookie. When true the cookie is only sent
# over HTTPS. Default false for local HTTP development; set to true in
# production behind TLS.
cookie_secure: false
# UI theme name. Supported themes: "indigo" (default), "mint", "maroon", "orange".
theme: "indigo"
# Session secret signs the login cookie. A random value was generated here;
# you can also override it via the FILETOASTER_SESSION_SECRET env var.
session_secret: %s
# Admin credentials. The admin password below is the hashed default ("admin");
# override it at runtime with the FILETOASTER_ADMIN_PASSWORD env var (preferred)
# or by replacing admin_password_hash here and restarting the server.
admin_user: admin
admin_password_hash: %s
`, home, tmpDir, secret, adminHash)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create config dir %q: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), ConfigFileMode); err != nil {
		return "", err
	}
	return path, nil
}

// generateSecret returns a random 32-byte hex string for the session secret.
func generateSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Load reads, parses, applies env overrides, and validates the config at path.
// It returns a human-readable error if the file is missing, malformed, or
// semantically invalid.
func Load(path string) (*Config, error) {
	// The config file holds the session secret and admin hash. Refuse to start
	// when it is readable or writable by anyone but the owner, before doing any
	// further work, so a loosened config file is caught first.
	if err := requireOwnerOnly(path, ConfigFileMode, "config file"); err != nil {
		return nil, err
	}
	cfg, err := parseConfig(path)
	if err != nil {
		return nil, err
	}
	cfg.applyEnvOverrides()
	// Validate before resolving env vars so a broken env reference is reported
	// against the config as written (e.g. "env var X is not set") rather than
	// after the Env field has been consumed and cleared.
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration in %q: %w", path, err)
	}
	cfg.resolveAllowedPaths()
	cfg.resolveS3Roots()
	// The built-in tmp_dir default may be created on start; a user-specified
	// tmp_dir was already required to exist by Validate, so only ensure the
	// default location exists here.
	if err := ensureTmpDir(cfg); err != nil {
		return nil, fmt.Errorf("setup tmp_dir %q: %w", cfg.TMPDir, err)
	}
	// The upload staging dir must also be private to the owner: staged uploads
	// may contain file bytes, so reject a tmp_dir that group or other can access.
	if err := requireOwnerOnly(cfg.TMPDir, TmpDirMode, "tmp_dir"); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadForEdit parses and validates the config at path without applying env
// overrides. Callers that persist the config back to disk (e.g. rotating the
// admin password) use it so the file's own values are kept instead of leaking
// env-set values onto disk.
func LoadForEdit(path string) (*Config, error) {
	cfg, err := parseConfig(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration in %q: %w", path, err)
	}
	return cfg, nil
}

// parseConfig reads and YAML-decodes the config at path with documented defaults
// filled in. It does not apply env overrides or validate.
func parseConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config file %q is not readable: %w", path, err)
	}

	// First, parse into a map to detect which fields are present in the file.
	var raw map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			raw = make(map[string]any)
		} else {
			return nil, fmt.Errorf("config file %q is not valid YAML or has the wrong structure: %w", path, err)
		}
	}

	cfg := DefaultConfig()
	// Now decode into the struct to get the values (with defaults for missing fields).
	dec = yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		if errors.Is(err, io.EOF) {
			// Empty file: keep defaults.
		} else {
			return nil, fmt.Errorf("config file %q is not valid YAML or has the wrong structure: %w", path, err)
		}
	}

	// Check for missing config fields and log warnings.
	checkMissingConfigFields(raw, cfg)

	cfg.SourcePath = path
	return cfg, nil
}

// checkMissingConfigFields uses reflection to find all fields in Config that have
// a yaml tag, and logs a warning for any that are missing from the raw config map.
func checkMissingConfigFields(raw map[string]any, cfg *Config) {
	defaults := DefaultConfig()
	v := reflect.ValueOf(cfg).Elem()
	t := v.Type()
	defaultsV := reflect.ValueOf(defaults).Elem()

	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		yamlTag := field.Tag.Get("yaml")
		if yamlTag == "" || yamlTag == "-" {
			continue
		}
		// Extract the yaml key name (before any comma options like ",omitempty")
		parts := strings.Split(yamlTag, ",")
		key := parts[0]
		// Optional fields (marked omitempty) are legitimately absent from the
		// file, so they never warn about a missing value.
		optional := len(parts) > 1 && strings.Contains(parts[1], "omitempty")

		// Skip fields that are not in the raw map (i.e., not explicitly set in config file)
		if _, ok := raw[key]; !ok {
			if optional {
				continue
			}
			// Get the default value for this field
			defaultVal := defaultsV.Field(i).Interface()
			slog.Warn("config value not set, using default", "key", key, "default", defaultVal)
		}
	}
}

// ChangeAdminPassword persists newHash as the admin password hash in the config
// file at path, leaving every other setting untouched. The caller is expected to
// have already hashed newPassword (see auth.HashPassword). If the
// FILETOASTER_ADMIN_PASSWORD env var is set at runtime, the resolver ignores this
// persisted hash in favour of the env var — so the change has no login effect
// until the env var is cleared.
func ChangeAdminPassword(path, newHash string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config file %q is not readable: %w", path, err)
	}

	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return fmt.Errorf("config file %q is not valid YAML: %w", path, err)
	}

	if err := updateAdminPasswordHash(&node, newHash); err != nil {
		return fmt.Errorf("update admin_password_hash: %w", err)
	}

	newData, err := yaml.Marshal(&node)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, newData, ConfigFileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ChangeTheme persists the theme name in the config file at path, leaving every
// other setting untouched. If the theme key doesn't exist, it adds it at the end.
func ChangeTheme(path, theme string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config file %q is not readable: %w", path, err)
	}

	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return fmt.Errorf("config file %q is not valid YAML: %w", path, err)
	}

	if err := updateTheme(&node, theme); err != nil {
		return fmt.Errorf("update theme: %w", err)
	}

	newData, err := yaml.Marshal(&node)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, newData, ConfigFileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// updateTheme finds the theme key in the YAML node tree and updates its value
// to the new theme, preserving all comments and formatting. If the key doesn't
// exist, it adds it at the end of the root mapping.
func updateTheme(node *yaml.Node, newTheme string) error {
	if node.Kind != yaml.DocumentNode {
		return errors.New("expected document node")
	}
	for _, doc := range node.Content {
		if err := updateMappingNode(doc, "theme", newTheme); err != nil {
			return err
		}
		// If the key was not found in the root mapping, add it at the end
		if !hasKey(doc, "theme") {
			keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "theme"}
			valueNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: newTheme}
			doc.Content = append(doc.Content, keyNode, valueNode)
		}
	}
	return nil
}

// updateAdminPasswordHash finds the admin_password_hash key in the YAML node
// tree and updates its value to newHash, preserving all comments and formatting.
// If the key doesn't exist, it adds it at the end of the root mapping.
func updateAdminPasswordHash(node *yaml.Node, newHash string) error {
	if node.Kind != yaml.DocumentNode {
		return errors.New("expected document node")
	}
	for _, doc := range node.Content {
		if err := updateMappingNode(doc, "admin_password_hash", newHash); err != nil {
			return err
		}
		// If the key was not found in the root mapping, add it at the end
		if !hasKey(doc, "admin_password_hash") {
			keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "admin_password_hash"}
			valueNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: newHash}
			doc.Content = append(doc.Content, keyNode, valueNode)
		}
	}
	return nil
}

func hasKey(node *yaml.Node, key string) bool {
	if node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

func updateMappingNode(node *yaml.Node, key, newValue string) error {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valueNode := node.Content[i+1]
		if keyNode.Value == key {
			valueNode.Value = newValue
			valueNode.Tag = "!!str"
			return nil
		}
		if valueNode.Kind == yaml.MappingNode {
			if err := updateMappingNode(valueNode, key, newValue); err != nil {
				return err
			}
		} else if valueNode.Kind == yaml.SequenceNode {
			for _, item := range valueNode.Content {
				if item.Kind == yaml.MappingNode {
					if err := updateMappingNode(item, key, newValue); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// applyEnvOverrides lets environment variables override file settings.
func (c *Config) applyEnvOverrides() {
	if v := os.Getenv("FILETOASTER_ADDR"); v != "" {
		c.Addr = v
	}
	if v := os.Getenv("FILETOASTER_MAX_TASKS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.MaxParallelTasks = n
		}
	}
	if v := os.Getenv("FILETOASTER_SHUTDOWN_TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.ShutdownTimeout = n
		}
	}
	if v := os.Getenv("FILETOASTER_GOMAXPROCS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.GOMAXPROCS = n
		}
	}
	if v := os.Getenv("FILETOASTER_TMP_DIR"); v != "" {
		c.TMPDir = v
	}
	if v := os.Getenv("FILETOASTER_UPLOAD_STALE_AFTER"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.UploadStaleAfter = n
		}
	}
	if v := os.Getenv("FILETOASTER_UPLOAD_SWEEP_INTERVAL"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.UploadSweepInterval = n
		}
	}
	if v := os.Getenv("FILETOASTER_UPLOAD_CHUNK_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.UploadChunkSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_UPLOAD_MAX_CONCURRENT_CHUNKS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.UploadMaxConcurrentChunks = n
		}
	}
	if v := os.Getenv("FILETOASTER_COPY_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.CopyBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_MOVE_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.MoveBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_COMPRESS_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.CompressBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_DECOMPRESS_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.DecompressBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_FINALIZE_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.FinalizeBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_DOWNLOAD_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1000 {
			c.DownloadBufferSize = n
		}
	}
	if v := os.Getenv("FILETOASTER_SEARCH_PARALLEL_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			c.SearchParallelWorkers = n
		}
	}
	if v := os.Getenv("FILETOASTER_SESSION_SECRET"); v != "" {
		c.SessionSecret = v
	}
	if v := os.Getenv("FILETOASTER_ALLOWED_PATHS"); v != "" {
		raw := splitAndTrim(v)
		aps := make([]AllowedPath, 0, len(raw))
		for _, p := range raw {
			if !filepath.IsAbs(p) {
				continue // skip invalid paths; validation will catch them in Validate()
			}
			info, err := os.Stat(p)
			if err != nil || !info.IsDir() {
				continue // skip non-existent or non-directory paths
			}
			aps = append(aps, AllowedPath{Name: displayName(p), Path: p})
		}
		c.AllowedPaths = aps
	}
	if v := os.Getenv("FILETOASTER_S3_ROOTS"); v != "" {
		// The value is a YAML document matching the s3_compatible_roots config
		// section (a list of root mappings). It replaces the file's roots; a
		// malformed document is ignored with a warning so a bad env value does
		// not brick startup when the file config is valid.
		var roots []S3CompatibleRoot
		if err := yaml.Unmarshal([]byte(v), &roots); err != nil {
			slog.Warn("ignoring FILETOASTER_S3_ROOTS: not valid YAML", "error", err)
		} else {
			c.S3CompatibleRoots = roots
		}
	}
	if v := os.Getenv("FILETOASTER_DEBUG"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Debug = b
		}
	}
	if v := os.Getenv("FILETOASTER_COOKIE_SECURE"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.CookieSecure = b
		}
	}
	if v := os.Getenv("FILETOASTER_SESSION_TTL_HOURS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			c.SessionTTLHours = n
		}
	}
	if v := os.Getenv("FILETOASTER_ADMIN_USER"); v != "" {
		c.AdminUser = v
	}
	if v := os.Getenv("FILETOASTER_THEME"); v != "" {
		c.Theme = v
	}
}

// splitAndTrim splits a comma/space-separated env value into non-empty parts.
func splitAndTrim(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	out := parts[:0:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// resolveAllowedPaths consumes each entry's Env by resolving it to a concrete
// absolute Path (env is used only when Path is empty, so Path takes precedence)
// and clears the Env field so the resolved path is what the server serves. This
// mutates the config, so it runs only in Load, not in LoadForEdit.
func (c *Config) resolveAllowedPaths() {
	for i := range c.AllowedPaths {
		ap := &c.AllowedPaths[i]
		if strings.TrimSpace(ap.Path) == "" && strings.TrimSpace(ap.Env) != "" {
			if resolved := os.Getenv(ap.Env); resolved != "" {
				ap.Path = filepath.Clean(resolved)
			}
		}
		if p := strings.TrimSpace(ap.Path); p != "" {
			ap.Path = filepath.Clean(p)
		}
		ap.Env = ""
	}
}

// validateS3Root checks a single S3CompatibleRoot entry. It returns one error
// string per problem found, labelled with the entry index. Rules:
//   - Name and Bucket are mandatory and Name must be unique across all roots
//     (local and S3 combined) — uniqueness across root types is checked by the
//     caller via the labels it passes here (see Validate).
//   - Exactly one of AccessKey/AccessKeyVar and exactly one of
//     SecretKey/SecretKeyVar must be set.
//   - If a *Var field is set, the referenced environment variable must exist
//     and be non-empty.
//   - Prefix must not escape upward (no ".." path segments).
func validateS3Root(root S3CompatibleRoot, i int) []string {
	var errs []string
	label := fmt.Sprintf("s3_compatible_roots[%d]", i)

	if strings.TrimSpace(root.Name) == "" {
		errs = append(errs, label+" name is required")
	}
	if strings.TrimSpace(root.Bucket) == "" {
		errs = append(errs, label+" bucket is required")
	}
	if strings.TrimSpace(root.Endpoint) != "" {
		if err := validateS3Endpoint(root.Endpoint); err != nil {
			errs = append(errs, fmt.Sprintf("%s %s", label, err))
		}
	}
	if p := strings.TrimSpace(root.Prefix); p != "" {
		cleaned := strings.TrimPrefix(strings.TrimSpace(p), "/")
		for _, seg := range strings.Split(cleaned, "/") {
			if seg == ".." {
				errs = append(errs, fmt.Sprintf("%s prefix %q must not contain \"..\" segments", label, p))
				break
			}
		}
	}

	errs = append(errs, validateS3KeyPair(label, "access_key", root.AccessKey, "access_key_var", root.AccessKeyVar)...)
	errs = append(errs, validateS3KeyPair(label, "secret_key", root.SecretKey, "secret_key_var", root.SecretKeyVar)...)

	return errs
}

// validateS3KeyPair checks the mutual-exclusivity rule for one credential:
// exactly one of the literal value or its env-var reference must be set, and a
// referenced env var must exist and be non-empty.
func validateS3KeyPair(label, literalField, literal, varField, varName string) []string {
	hasLiteral := strings.TrimSpace(literal) != ""
	hasVar := strings.TrimSpace(varName) != ""
	switch {
	case hasLiteral && hasVar:
		return []string{fmt.Sprintf("%s %s and %s are mutually exclusive (set exactly one)", label, literalField, varField)}
	case !hasLiteral && !hasVar:
		return []string{fmt.Sprintf("%s must set one of %s or %s", label, literalField, varField)}
	case hasVar && strings.TrimSpace(os.Getenv(varName)) == "":
		return []string{fmt.Sprintf("%s %s references env var %q which is not set or is empty", label, varField, varName)}
	}
	return nil
}

// validateS3Endpoint verifies an optional custom endpoint is an absolute
// http(s) URL. An empty endpoint (default AWS) is accepted.
func validateS3Endpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("endpoint %q is not a valid URL: %w", endpoint, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("endpoint %q must use the http or https scheme", endpoint)
	}
	if u.Host == "" {
		return fmt.Errorf("endpoint %q has no host", endpoint)
	}
	return nil
}

// resolveS3Roots resolves each S3 root's AccessKeyVar/SecretKeyVar to their
// environment values, stores them in AccessKey/SecretKey, and clears the *Var
// fields so resolved credentials are what the server uses. Like
// resolveAllowedPaths this mutates the config and runs only in Load, not in
// LoadForEdit (which persists the file's own values).
func (c *Config) resolveS3Roots() {
	for i := range c.S3CompatibleRoots {
		root := &c.S3CompatibleRoots[i]
		if strings.TrimSpace(root.AccessKey) == "" && strings.TrimSpace(root.AccessKeyVar) != "" {
			root.AccessKey = os.Getenv(root.AccessKeyVar)
		}
		if strings.TrimSpace(root.SecretKey) == "" && strings.TrimSpace(root.SecretKeyVar) != "" {
			root.SecretKey = os.Getenv(root.SecretKeyVar)
		}
		root.Prefix = strings.Trim(strings.TrimSpace(root.Prefix), "/")
		root.AccessKeyVar = ""
		root.SecretKeyVar = ""
	}
}

// displayName returns a reasonable icon label for a raw path taken from the
// FILETOASTER_ALLOWED_PATHS env var. It uses the path's base element, falling
// back to "Files" for roots like "/" or ".".
func displayName(path string) string {
	base := filepath.Base(filepath.Clean(path))
	if base == "." || base == "/" || base == string(filepath.Separator) {
		return "Files"
	}
	return base
}

// tmpDirIsDefault reports whether TMPDir is the built-in default location rather
// than a value the operator chose. Only the default is eligible for on-start
// creation; any other value is operator-provided and must already exist (checked
// by Validate). Comparison is path-cleaned so a redundant "." or trailing
// separator does not make an equal path look custom.
func (c *Config) tmpDirIsDefault() bool {
	return filepath.Clean(c.TMPDir) == filepath.Clean(defaultTmpDir())
}

// ensureTmpDir creates TMPDir when it is the built-in default location. A
// user-provided tmp_dir is left untouched: Validate already rejected a missing
// or non-directory value, so the server fails to start instead of creating an
// arbitrary path. It is created owner-only so staged uploads are private.
func ensureTmpDir(c *Config) error {
	if c.tmpDirIsDefault() {
		return os.MkdirAll(c.TMPDir, EnsureTmpDirMode)
	}
	return nil
}

// requireOwnerOnly verifies that path is private to its owner: group and other
// must have no permissions, and the owner must hold the required perm bits. It
// is used for the config file (session secret + admin hash) and the upload
// staging dir (file bytes), both of which must not be readable or writable by
// another local user. On failure it returns an actionable error that names the
// chmod command to fix the permissions.
func requireOwnerOnly(path string, wantPerm os.FileMode, label string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	perm := info.Mode().Perm()
	if perm&0o077 != 0 || perm&wantPerm != wantPerm {
		return fmt.Errorf("%s %q has permissions %o, but only the owner should access it (expected %o). Fix it with: chmod %o %q", label, path, perm, wantPerm, wantPerm, path)
	}
	return nil
}

// Validate checks that all required settings are present and sane. The returned
// error lists every problem found, joined with "; ".
func (c *Config) Validate() error {
	var errs []string

	if c.Addr == "" {
		errs = append(errs, "addr must not be empty")
	} else if _, err := net.ResolveTCPAddr("tcp", c.Addr); err != nil {
		errs = append(errs, fmt.Sprintf("addr %q is not a valid TCP address: %v", c.Addr, err))
	}

	if len(c.AllowedPaths) == 0 {
		errs = append(errs, "allowed_paths must contain at least one directory")
	}
	for i, ap := range c.AllowedPaths {
		label := fmt.Sprintf("allowed_paths[%d]", i)
		if strings.TrimSpace(ap.Name) == "" {
			errs = append(errs, label+" name is required")
		}
		hasPath := strings.TrimSpace(ap.Path) != ""
		hasEnv := strings.TrimSpace(ap.Env) != ""
		if !hasPath && !hasEnv {
			errs = append(errs, label+" must set one of path or env")
			continue
		}
		var target string
		var source string
		if hasPath {
			target = ap.Path
			source = "path"
		} else {
			target = os.Getenv(ap.Env)
			source = "env var " + ap.Env
		}
		if strings.TrimSpace(target) == "" {
			errs = append(errs, fmt.Sprintf("%s resolves to an empty path (%s is not set or is empty)", label, source))
			continue
		}
		if !filepath.IsAbs(target) {
			errs = append(errs, fmt.Sprintf("%s %q is not an absolute path", label, target))
			continue
		}
		info, err := os.Stat(target)
		switch {
		case err != nil:
			errs = append(errs, fmt.Sprintf("%s %q does not exist or is not accessible: %v", label, target, err))
		case !info.IsDir():
			errs = append(errs, fmt.Sprintf("%s %q is not a directory", label, target))
		}
	}

	for i, root := range c.S3CompatibleRoots {
		errs = append(errs, validateS3Root(root, i)...)
	}

	// Root names must be unique across local and S3 roots: the frontend keys
	// its routing off the name.
	seen := make(map[string]bool, len(c.AllowedPaths)+len(c.S3CompatibleRoots))
	for _, ap := range c.AllowedPaths {
		name := strings.TrimSpace(ap.Name)
		if name != "" {
			if seen[name] {
				errs = append(errs, fmt.Sprintf("root name %q is used more than once", name))
			}
			seen[name] = true
		}
	}
	for _, root := range c.S3CompatibleRoots {
		name := strings.TrimSpace(root.Name)
		if name == "" {
			continue // already reported as missing
		}
		if seen[name] {
			errs = append(errs, fmt.Sprintf("root name %q is used more than once", name))
		}
		seen[name] = true
	}

	if c.MaxParallelTasks < 1 {
		errs = append(errs, "max_parallel_tasks must be at least 1")
	}
	if c.ShutdownTimeout < 0 {
		errs = append(errs, "shutdown_timeout_seconds must be >= 0")
	}
	if c.GOMAXPROCS < 0 {
		errs = append(errs, "gomaxprocs must be >= 0 (0 = Go runtime default)")
	}
	if c.SessionSecret == "" {
		errs = append(errs, "session_secret is required (set FILETOASTER_SESSION_SECRET or config.session_secret)")
	}
	if strings.TrimSpace(c.AdminUser) == "" {
		errs = append(errs, "admin_user is required (set FILETOASTER_ADMIN_USER or config.admin_user)")
	}
	if c.TMPDir == "" {
		errs = append(errs, "tmp_dir must not be empty")
	} else if !c.tmpDirIsDefault() {
		// A user-provided tmp_dir is never auto-created: it must already exist.
		// Only the built-in default location may be missing and get created at
		// startup (see Load).
		info, err := os.Stat(c.TMPDir)
		switch {
		case err != nil:
			errs = append(errs, fmt.Sprintf("tmp_dir %q does not exist or is not accessible: %v", c.TMPDir, err))
		case !info.IsDir():
			errs = append(errs, fmt.Sprintf("tmp_dir %q is not a directory", c.TMPDir))
		}
	}
	if c.UploadStaleAfter < 1 {
		errs = append(errs, "upload_stale_after must be at least 1 hour")
	}
	if c.UploadSweepInterval < 1 {
		errs = append(errs, "upload_sweep_interval must be at least 1 hour")
	}
	if c.UploadChunkSize < 1 || c.UploadChunkSize > 1000 {
		errs = append(errs, "upload_chunk_size must be an integer between 1 and 1000 (MB)")
	}
	if c.UploadMaxConcurrentChunks < 1 {
		errs = append(errs, "upload_max_concurrent_chunks must be at least 1")
	}
	if c.CopyBufferSize < 1 || c.CopyBufferSize > 1000 {
		errs = append(errs, "copy_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.MoveBufferSize < 1 || c.MoveBufferSize > 1000 {
		errs = append(errs, "move_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.CompressBufferSize < 1 || c.CompressBufferSize > 1000 {
		errs = append(errs, "compress_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.DecompressBufferSize < 1 || c.DecompressBufferSize > 1000 {
		errs = append(errs, "decompress_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.FinalizeBufferSize < 1 || c.FinalizeBufferSize > 1000 {
		errs = append(errs, "finalize_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.DownloadBufferSize < 1 || c.DownloadBufferSize > 1000 {
		errs = append(errs, "download_buffer_size must be an integer between 1 and 1000 (MB)")
	}
	if c.SearchParallelWorkers < 1 {
		errs = append(errs, "search_parallel_workers must be at least 1")
	}
	if c.SessionTTLHours < 1 {
		errs = append(errs, "session_ttl_hours must be at least 1")
	}
	if strings.TrimSpace(c.Theme) == "" {
		errs = append(errs, "theme must not be empty")
	} else if c.Theme != "indigo" && c.Theme != "mint" && c.Theme != "maroon" && c.Theme != "orange" {
		errs = append(errs, fmt.Sprintf("theme %q is not valid; supported themes are 'indigo', 'mint', 'maroon' and 'orange'", c.Theme))
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Save writes the config to path atomically with 0600 permissions, since it may
// contain the session secret. YAML is marshalled with 2-space indentation to
// match the example configs.
func (c *Config) Save(path string) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		enc.Close()
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data := buf.Bytes()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, ConfigFileMode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// UploadStaleAfterDuration converts the integer-hours UploadStaleAfter into a
// duration (hours * time.Hour).
func (c *Config) UploadStaleAfterDuration() time.Duration {
	return time.Duration(c.UploadStaleAfter) * time.Hour
}

// UploadSweepIntervalDuration converts the integer-hours UploadSweepInterval
// into a duration (hours * time.Hour).
func (c *Config) UploadSweepIntervalDuration() time.Duration {
	return time.Duration(c.UploadSweepInterval) * time.Hour
}
