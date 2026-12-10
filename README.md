<p align="center">
  <img src="client/static/filetoaster-logo.svg" alt="FileToaster Logo">
</p>

<h1 align="center">FileToaster</h1>

<p align="center">
  <strong>Fast, beautiful, multi-window file manager for self-hosted setups and homelabs</strong>
</p>

<p align="center">
  <a href="#features--goals"><strong>Features</strong></a> •
  <a href="#limitations"><strong>Limitations</strong></a> •
  <a href="#docker--docker-run"><strong>Docker</strong></a> •
  <a href="#other-installation-methods"><strong>Install</strong></a> •
  <a href="#configuration"><strong>Config</strong></a> •
  <a href="#change-password-caveat"><strong>Change Password</strong></a> •
  <a href="#license"><strong>License</strong></a>
</p>

---

## Screenshot

![FileToaster Screenshot](screenshot.jpg)

---

## Table of Contents

- [Features & Goals](#features--goals)
- [Limitations](#limitations)
- [Docker & Docker Run](#docker--docker-run)
- [Other Installation Methods](#other-installation-methods)
- [S3-Compatible Storage Roots](#s3-compatible-storage-roots)
- [Configuration](#configuration)
  - [Config File Parameters](#config-file-parameters)
  - [Config File Example](#config-file-example)
  - [Environment Variable Overrides](#environment-variable-overrides)
- [Change Password Caveat](#change-password-caveat)
- [Show Your Support](#show-your-support)
- [Security](#security)
- [License](#license)

---

## Features & Goals

FileToaster is a modern, self-hosted file manager built for homelabs and personal infrastructure. It combines a beautiful SvelteKit frontend with a high-performance Go backend, all packaged as a single embedded binary.

| Feature | Description |
|---------|-------------|
| **Multiple Roots** | Configure multiple root directories via `allowed_paths` in config YAML or environment variables. Each root appears as a folder icon on the desktop. |
| **Fast & Beautiful** | SvelteKit + TailwindCSS frontend with smooth animations, draggable/resizable windows, and a polished desktop-like experience. |
| **Multi-Window** | Open many file manager windows side-by-side. Each window maintains its own navigation state and selection. |
| **Asynchronous Tasks** | All file operations (copy, move, delete, compress, decompress, upload, download) run as tracked background tasks with real-time progress via SSE. |
| **Task Management** | Live task panel shows queued/running tasks with progress bars, transfer rates, file counts, and cancel controls. Tasks survive browser refresh. |
| **Jump to Path** | Type or paste any absolute path directly into the taskbar to navigate instantly — no clicking through folder trees required. |
| **Drag & Drop** | Intra-window drag-and-drop for copy/move between open windows with explicit mode selection dialog. |
| **Upload & Download** | Chunked, resumable uploads with drag-and-drop (files) and folder picker (toolbar). Single-file streaming downloads with one-time tokens. |
| **Compression/Decompression** | Create and extract `.zip`, `.tar`, `.tar.gz`/`.tgz` archives as tracked async tasks with zip-slip protection. |
| **Keyboard Shortcuts** | Full keyboard navigation (arrows, modifiers) plus shortcuts for all actions (`?` to show overlay). |
| **Context Menus** | Right-click anywhere for contextual actions — folder, file, multi-selection, and empty space each get relevant menus. |
| **Information Panel** | Get detailed metadata (recursive size, file/dir counts, permissions, timestamps) for any selection. |
| **File Search** | Recursive search with case-insensitive substring, extension, size, and created/modified date filters. Runs as a tracked async task streaming results. |
| **Image Preview** | Open images in a dedicated preview window. Opens on Enter or double-click from file windows and search results. |
| **Text Preview** | Open text files (code, logs, configs, etc.) in a dedicated preview window. Opens on Enter or double-click from file windows and search results. |
| **Preview Archived Files** | Preview the contents of `.zip`, `.tar`, and `.tar.gz`/`.tgz` archives. Opens on Enter, double-click, or the "Preview" context-menu action and shows the number of files and folders, the archive size, the estimated extracted size, and the root-level file/folder list. Archived files also get a dedicated archive icon. |
| **Self-Hosted Friendly** | Single binary, no database, config via YAML + env vars, runs as non-root, perfect for homelabs and containers. |
| **FTP/SFTP Replacement** | Access and manage files over HTTP(S) with a modern web UI — no FTP/SFTP server needed; works through firewalls, reverse proxies, and VPNs. |

---

## Limitations

- **Large Directories**: Very large numbers of files or directories (hundreds of thousands+) may hit performance limits in directory listing and tree rendering.
- **No Database**: All task state is in-memory and resets on server restart (by design for simplicity).
- **Compression Formats**: Only stdlib-supported formats (zip, tar, tar.gz). No bz2, xz, lz4, zstd, rar, 7z, or standalone `.gz`.
- **Single-User**: Designed for single-admin use; no multi-user support or ACLs.

---

## Docker & Docker Run

The container uses Alpine Linux with a flexible entrypoint that supports the **PUID/PGID** pattern. By default it runs as UID:GID **65532** (the standard nonroot user), but you can override this to run as your host user.

### Quick Start (default nonroot user)

```bash
docker run -d \
  --name filetoaster \
  -p 8080:8080 \
  ghcr.io/zeeshanabid/filetoaster:latest
```

### Run as Your Host User (recommended for bind mounts)

Pass `PUID` and `PGID` to match your host user — this makes bind-mounted volumes directly writable without permission issues:

```bash
docker run -d \
  --name filetoaster \
  -p 8080:8080 \
  -e PUID="$(id -u)" \
  -e PGID="$(id -g)" \
  -e FILETOASTER_SESSION_SECRET="$(openssl rand -hex 32)" \
  -e FILETOASTER_ADMIN_PASSWORD="changeme" \
  -v /path/to/your/data:/data \
  -v "/home/$(whoami)/.filetoaster":"/home/filetoaster/.filetoaster" \
  ghcr.io/zeeshanabid/filetoaster:latest
```

### Persistent Config with Named Volume

Use a Docker named volume for config/upload staging (managed by Docker with correct permissions):

```bash
docker run -d \
  --name filetoaster \
  -p 8080:8080 \
  -v /mnt/data:/data \
  -v filetoaster-config:/home/filetoaster/.filetoaster \
  -e FILETOASTER_SESSION_SECRET="$(openssl rand -hex 32)" \
  -e FILETOASTER_ADMIN_PASSWORD="changeme" \
  ghcr.io/zeeshanabid/filetoaster:latest
```

### Default Credentials

| Field | Default |
|-------|---------|
| Username | `admin` |
| Password | `admin` (change immediately via **Change Password** in UI or set `FILETOASTER_ADMIN_PASSWORD`) |

> **⚠️ Important**: If you **don't** pass `PUID`/`PGID`, the container runs as UID:GID **65532:65532** (the built-in nonroot user). Ensure your mounted volumes are writable by this user, or use the `PUID`/`PGID` override above to match your host user.

---

## Other Installation Methods

### Build from Source

```bash
# Prerequisites: Go 1.27+, Node 18+, make
git clone https://github.com/zeeshanabid/FileToaster.git
cd FileToaster

# Build everything (frontend + embedded Go binary)
make build

# Run the binary
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local
FILETOASTER_SESSION_SECRET="$(openssl rand -hex 32)" ./server/bin/server
```

The binary will be at `server/bin/server` (or `server/bin/filetoaster` in Docker build).

---

## S3-Compatible Storage Roots

FileToaster supports **S3-compatible storage roots** (AWS S3, MinIO, DigitalOcean Spaces, Wasabi, Backblaze B2, Google Cloud Storage, etc.) that appear alongside local roots on the desktop with full feature parity.

### Key Features

| Feature | Description |
|---------|-------------|
| **Multiple Providers** | Works with any S3-compatible API (AWS S3, MinIO, DigitalOcean Spaces, Wasabi, Backblaze B2, GCS, etc.) |
| **Authentication** | Access Key + Secret Key per root with support for environment variable references (`access_key_var`, `secret_key_var`) |
| **Full Parity** | All operations work identically to local roots: list, download, upload, delete, copy, move, rename, mkdir, info, search, compress, decompress, preview |
| **Cross-Type Operations** | Seamless copy/move between local↔local, S3↔local, and S3↔S3 (same or different endpoints) |
| **UI Integration** | S3 roots appear as folder icons with a distinguishing S3 marker badge |
| **Security** | Path traversal protection (no `../` escapes), credentials resolved at startup and cleared from memory |

### Configuration

Add `s3_compatible_roots` array to your config.yaml alongside `allowed_paths`:

```yaml
s3_compatible_roots:
  - name: "AWS S3 Bucket"
    bucket: "my-app-data"
    endpoint: "https://s3.amazonaws.com"
    region: "us-east-1"
    access_key_var: "AWS_ACCESS_KEY_ID"
    secret_key_var: "AWS_SECRET_ACCESS_KEY"
    prefix: "production/"

  - name: "MinIO Local"
    bucket: "filetoaster"
    endpoint: "http://minio:9000"
    region: "us-east-1"
    access_key: "minioadmin"
    secret_key: "minioadmin"
    prefix: ""

  - name: "DigitalOcean Spaces"
    bucket: "my-space"
    endpoint: "https://nyc3.digitaloceanspaces.com"
    region: "nyc3"
    access_key_var: "DO_SPACES_KEY"
    secret_key_var: "DO_SPACES_SECRET"
    prefix: "backups/"
```

### Credential Configuration

- **Exactly one** of `access_key` or `access_key_var` must be set (not both, not neither)
- **Exactly one** of `secret_key` or `secret_key_var` must be set (not both, not neither)
- If `*_var` is used, the referenced environment variable **must exist and be non-empty at startup**
- At startup, all `*_var` references are resolved to their values and the `*_var` fields are cleared from memory

### Supported Operations

| Operation | Local | S3 | Cross-Type (Local↔S3, S3↔S3) |
|-----------|-------|-----|------------------------------|
| List | ✅ | ✅ | N/A |
| Download | ✅ | ✅ | ✅ |
| Upload | ✅ | ✅ | ✅ |
| Delete | ✅ | ✅ | ✅ |
| Copy | ✅ | ✅ | ✅ |
| Move | ✅ | ✅ | ✅ |
| Rename | ✅ | ✅ | ✅ |
| Mkdir | ✅ | ✅ | N/A |
| Info | ✅ | ✅ | N/A |
| Search | ✅ | ✅ | N/A |
| Compress | ✅ | ✅ | ✅ |
| Decompress | ✅ | ✅ | ✅ |
| Preview | ✅ | ✅ | N/A |
| Truncate | ✅ | ❌ | N/A |

### Unsupported Operations (Hidden in UI)

1. **Truncate** - S3 objects are immutable; would require download → truncate → re-upload (not atomic)
2. **Hard Links / Inode Operations** - S3 has no concept of hard links, inodes
3. **File Permissions (chmod/chown)** - S3 uses ACLs/IAM policies, not Unix permissions
4. **Symlinks** - S3 has no symlink support
5. **Extended Attributes** - Limited to S3 object metadata/tags
6. **Atomic Rename Across Buckets** - Cross-bucket rename requires copy+delete (not atomic)

### Cross-Type Transfer Details

- **Local → S3**: Stream local file → S3 multipart upload
- **S3 → Local**: S3 GetObject → write to local filesystem
- **S3 → S3 (same endpoint)**: Server-side CopyObject (fast, no data transfer through server)
- **S3 → S3 (different endpoints)**: Download to tmp_dir → Upload (uses temporary staging)

### Temporary Storage

Operations requiring download-process-upload (compress, decompress, cross-endpoint copy/move) use the existing `tmp_dir` with the same cleanup routine (`upload_stale_after`, `upload_sweep_interval`).

---

## Configuration

### Config File Resolution Order

1. `--config-file <path>` CLI flag
2. `FILETOASTER_CONFIG` environment variable
3. `./config.yaml` (current working directory)
4. `~/.filetoaster/config.yaml` (auto-created on first run if none exist)

### Config File Parameters

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `addr` | string | No | Bind address (default `:8080`) |
| `allowed_paths` | array | **Yes** | List of root directories to serve |
| `allowed_paths[].name` | string | **Yes** | Display name for the root |
| `allowed_paths[].path` | string | No* | Absolute path to the root |
| `allowed_paths[].env` | string | No* | Env var containing absolute path |
| `s3_compatible_roots` | array | No | List of S3-compatible storage roots to serve |
| `s3_compatible_roots[].name` | string | **Yes** | Display name for the root (unique across all roots) |
| `s3_compatible_roots[].bucket` | string | **Yes** | S3 bucket name |
| `s3_compatible_roots[].endpoint` | string | No | Custom S3-compatible endpoint URL (empty = AWS S3) |
| `s3_compatible_roots[].region` | string | No | Bucket region (e.g. `us-east-1`) |
| `s3_compatible_roots[].access_key` | string | No* | Literal access key ID (mutually exclusive with `access_key_var`) |
| `s3_compatible_roots[].access_key_var` | string | No* | Env var name holding the access key ID |
| `s3_compatible_roots[].secret_key` | string | No* | Literal secret access key (mutually exclusive with `secret_key_var`) |
| `s3_compatible_roots[].secret_key_var` | string | No* | Env var name holding the secret access key |
| `s3_compatible_roots[].prefix` | string | No | Object-key prefix restricting the root to a bucket subdirectory |
| `max_parallel_tasks` | int | No | Concurrent task limit (default 4, min 1) |
| `shutdown_timeout_seconds` | int | No | Graceful shutdown deadline in seconds (default 30, min 0) |
| `debug` | bool | No | Enable debug logging (default false) |
| `gomaxprocs` | int | No | GOMAXPROCS value (default 0 = runtime, min 0) |
| `tmp_dir` | string | No | Upload staging directory (default `~/.filetoaster/tmp_uploads`) |
| `upload_chunk_size` | int | No | Chunk size in MB (default 4, range 1-1000) |
| `upload_max_concurrent_chunks` | int | No | Global concurrent chunk limit (default 4, min 1) |
| `upload_stale_after` | int | No | Hours before staged upload cleanup (default 24, min 1) |
| `upload_sweep_interval` | int | No | Sweep interval in hours (default 1, min 1) |
| `copy_buffer_size` | int | No | Copy buffer size in MB (default 8, range 1-1000) |
| `move_buffer_size` | int | No | Move buffer size in MB (default 8, range 1-1000) |
| `compress_buffer_size` | int | No | Compress buffer size in MB (default 8, range 1-1000) |
| `decompress_buffer_size` | int | No | Decompress buffer size in MB (default 8, range 1-1000) |
| `finalize_buffer_size` | int | No | Finalize (upload commit) buffer size in MB (default 8, range 1-1000) |
| `download_buffer_size` | int | No | Download buffer size in MB (default 8, range 1-1000) |
| `search_parallel_workers` | int | No | Parallel workers for a single search operation (default 1, min 1) |
| `cookie_secure` | bool | No | Set Secure flag on session cookie; `true` for HTTPS production (default false) |
| `session_ttl_hours` | int | No | Session time-to-live in hours (default 720 = 30 days, min 1) |
| `theme` | string | No | UI theme name: `indigo` (default), `mint`, `maroon` or `orange` |
| `session_secret` | string | **Yes** | HMAC secret for session cookies |
| `admin_user` | string | No | Admin username (default `admin`) |
| `admin_password_hash` | string | No | Argon2id hash (overridden by env) |

*At least one of `path` or `env` must be set per entry. `path` takes precedence if both present.

*For S3 roots, exactly one of `access_key`/`access_key_var` and one of `secret_key`/`secret_key_var` must be set per entry. If a `*_var` is used, the referenced environment variable must exist and be non-empty at startup.

### Config File Example

```yaml
# FileToaster configuration
# Copy to config.yaml and adjust

addr: ":8080"

allowed_paths:
  - name: Documents
    path: /data/documents
  - name: SharedDrive
    env: SHARED_DRIVE_PATH
  - name: Root
    path: /

# S3-compatible storage roots served alongside the local roots. Each entry
# needs a unique name and bucket; credentials come from exactly one source per
# key (access_key or access_key_var, secret_key or secret_key_var). The
# referenced env vars must exist and be non-empty at startup.
s3_compatible_roots:
  - name: "AWS S3 Bucket"
    bucket: "my-app-data"
    endpoint: "https://s3.amazonaws.com"
    region: "us-east-1"
    access_key_var: "AWS_ACCESS_KEY_ID"
    secret_key_var: "AWS_SECRET_ACCESS_KEY"
    prefix: "production/"
  - name: "MinIO Local"
    bucket: "filetoaster"
    endpoint: "http://minio:9000"
    region: "us-east-1"
    access_key: "minioadmin"
    secret_key: "minioadmin"

max_parallel_tasks: 4
shutdown_timeout_seconds: 30
debug: false
gomaxprocs: 0

tmp_dir: /home/nonroot/.filetoaster/tmp_uploads
upload_chunk_size: 4
upload_max_concurrent_chunks: 4
upload_stale_after: 24
upload_sweep_interval: 1

# Buffer sizes (in MB, integer 1-1000) - default 8 MB
# For SSDs: 8-16 MB for better throughput
# For HDDs: 4-8 MB to reduce seek overhead
copy_buffer_size: 8
move_buffer_size: 8
compress_buffer_size: 8
decompress_buffer_size: 8
finalize_buffer_size: 8
download_buffer_size: 8

# Number of parallel workers for a single search operation. Each worker
# processes directories from a shared FIFO queue. Default 1 (sequential).
# Must be at least 1.
search_parallel_workers: 1

# Set Secure flag on session cookie. When true the cookie is only sent
# over HTTPS. Default false for local HTTP development; set to true in
# production behind TLS.
cookie_secure: false

# Session time-to-live in hours. Default 720 (30 days). Must be at least 1.
session_ttl_hours: 720

# UI theme name. Supported themes:
#   "indigo" — dark indigo desktop theme (default)
#   "mint"   — soft light theme with white background and mint accents
#   "maroon" — dark theme with maroon background and maroon/gold accents
#   "orange" — soft light theme with white background and orange accents
theme: "indigo"

session_secret: "change-me-in-production"
admin_user: admin
admin_password_hash: ""  # Set via FILETOASTER_ADMIN_PASSWORD env var
```

### Environment Variable Overrides

All config parameters (except `admin_password_hash`) can be overridden via environment variables:

| Config Parameter | Environment Variable |
|------------------|---------------------|
| `addr` | `FILETOASTER_ADDR` |
| `max_parallel_tasks` | `FILETOASTER_MAX_TASKS` |
| `shutdown_timeout_seconds` | `FILETOASTER_SHUTDOWN_TIMEOUT` |
| `debug` | `FILETOASTER_DEBUG` |
| `gomaxprocs` | `FILETOASTER_GOMAXPROCS` |
| `tmp_dir` | `FILETOASTER_TMP_DIR` |
| `upload_chunk_size` | `FILETOASTER_UPLOAD_CHUNK_SIZE` |
| `upload_max_concurrent_chunks` | `FILETOASTER_UPLOAD_MAX_CONCURRENT_CHUNKS` |
| `upload_stale_after` | `FILETOASTER_UPLOAD_STALE_AFTER` |
| `upload_sweep_interval` | `FILETOASTER_UPLOAD_SWEEP_INTERVAL` |
| `copy_buffer_size` | `FILETOASTER_COPY_BUFFER_SIZE` |
| `move_buffer_size` | `FILETOASTER_MOVE_BUFFER_SIZE` |
| `compress_buffer_size` | `FILETOASTER_COMPRESS_BUFFER_SIZE` |
| `decompress_buffer_size` | `FILETOASTER_DECOMPRESS_BUFFER_SIZE` |
| `finalize_buffer_size` | `FILETOASTER_FINALIZE_BUFFER_SIZE` |
| `download_buffer_size` | `FILETOASTER_DOWNLOAD_BUFFER_SIZE` |
| `search_parallel_workers` | `FILETOASTER_SEARCH_PARALLEL_WORKERS` |
| `cookie_secure` | `FILETOASTER_COOKIE_SECURE` |
| `session_ttl_hours` | `FILETOASTER_SESSION_TTL_HOURS` |
| `theme` | `FILETOASTER_THEME` |
| `session_secret` | `FILETOASTER_SESSION_SECRET` |
| `admin_user` | `FILETOASTER_ADMIN_USER` |
| `allowed_paths` (comma-separated paths) | `FILETOASTER_ALLOWED_PATHS` |
| `s3_compatible_roots` (YAML list) | `FILETOASTER_S3_ROOTS` |
| Config file path | `FILETOASTER_CONFIG` |
| *(no direct env override for hash)* | `FILETOASTER_ADMIN_PASSWORD` (sets password at runtime) |

**Required**: `FILETOASTER_SESSION_SECRET` must be set via environment variable or in config file. `admin_user` must be set via `FILETOASTER_ADMIN_USER` environment variable or in config file.

**Optional**: `FILETOASTER_ADMIN_PASSWORD` — when set, generates the Argon2id hash at runtime and takes precedence over `admin_password_hash` in config and the default `admin` password.

### Buffer Size Recommendations

The default buffer size of **8 MB** works well for most setups. You can tune per-operation buffers based on your storage type:

| Storage Type | Recommended Range | Notes |
|--------------|-------------------|-------|
| **SSD / NVMe** | 8–16 MB | Larger buffers maximize throughput on fast random-access storage |
| **HDD** | 4–8 MB | Smaller buffers reduce seek overhead and memory pressure on spinning disks |
| **Network / NAS** | 8–16 MB | Larger buffers help amortize network latency |

All buffer sizes are specified in **MB** (integer 1-1000). Use the environment variables (e.g., `FILETOASTER_COPY_BUFFER_SIZE=16`) for quick adjustments without editing the config file.

---

## Change Password Caveat

> **⚠️ Important**: If `FILETOASTER_ADMIN_PASSWORD` is set in the environment, the **Change Password** feature in the UI will **not** override it. The environment variable always takes precedence at runtime. To change the password when using the env var, update the environment variable and restart the container/server.

---

## Show Your Support

If FileToaster helps you manage your files, please consider giving it a star!

[![GitHub Stars](https://img.shields.io/github/stars/zeeshanabid/FileToaster?style=social)](https://github.com/zeeshanabid/FileToaster/stargazers)

---

## Security

If you discover a security vulnerability, please report it **privately** via GitHub Security Advisories instead of using the public issue tracker:

👉 **[https://github.com/zeeshanabid/FileToaster/security/advisories](https://github.com/zeeshanabid/FileToaster/security/advisories)**

---

## License

Copyright (c) 2026 Zeeshan Abid.

This project is **MIT licensed**. See [LICENSE](LICENSE) for details.

---

<p align="center">
  Made with ❤️ for homelabs and self-hosters everywhere.
</p>