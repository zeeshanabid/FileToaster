// Server helpers for the file-manager window: fetching the allowed-path roots
// and listing a single directory. Paths are sent in the request body (POST), so
// long or special-character paths are never URL-encoded into a query string.
//
// S3 support: paths travel as typed references (see `refs.ts`). A client path
// `/s3/{root}/{key}` is sent as { type: 's3', root, path: key }; local paths as
// { type: 'local', path }. The server returns S3 entries in typed form (a key
// relative to the root's prefix plus rootType/root), which are rebuilt here into
// the client's virtual `/s3/{root}/{key}` form so navigation and operations work
// uniformly across root types.
import { toPathRef, toPathRefs, virtualPath } from '$lib/fs/refs';

export interface Entry {
  path: string;
  name: string;
  type: 'file' | 'dir';
  size: number;
  // ISO-8601 timestamps from the server.
  created: string;
  modified: string;
  // Set by the server for entries served from an S3 root: "s3" plus the root
  // name. `path` then holds the key relative to the root's prefix and is
  // rebuilt into the virtual `/s3/{root}/{key}` form client-side. Absent for
  // local roots.
  rootType?: string;
  root?: string;
}

export interface Listing {
  path: string;
  entries: Entry[];
}

// FileInfo is the per-path payload returned by the information endpoint. Size is
// the on-disk size of the file, or the recursive on-disk total (every file in
// every sub-directory) for directories — the space actually allocated, like
// `du`, not the logical byte count. FileCount and DirCount are
// the number of files / sub-directories found within the path, walked to the
// deepest level. Perms is the classic ten-char Unix string (e.g. "drwxr-xr-x");
// PermsOct is the numeric mode (e.g. "0755").
export interface FileInfo {
  path: string;
  name: string;
  type: 'file' | 'dir';
  size: number;
  fileCount: number;
  dirCount: number;
  perms: string;
  permsOctal: string;
  created: string;
  modified: string;
  // Set by the server for info computed on an S3 root: "s3" plus the root name.
  // `path` then holds the key relative to the root's prefix and is rebuilt into
  // the virtual `/s3/{root}/{key}` form client-side. Absent for local roots.
  rootType?: string;
  root?: string;
}

export interface FileInfos {
  items: FileInfo[];
}

// TaskProgress is the byte/file accounting and throughput for a task. It maps to
// the server's task.ByteProgress: Total/Done are bytes processed (for copy, the
// bytes copied), FilesTotal/FilesDone are the files processed, and RatePerSec is
// the smoothed bytes-per-second throughput used to render KB/s or MB/s.
export interface TaskProgress {
  total: number;
  done: number;
  filesTotal: number;
  filesDone: number;
  ratePerSec: number;
}

// Task is a tracked async operation. It maps to the server's task.Task. Status is
// one of queued, running, finished, failed, cancelled. Bytes carries the live
// progress; Meta is operation-specific (opaque to the client) and, for copy,
// holds the resolved plan (items with their final, possibly renamed, dst).
export type TaskStatus = 'queued' | 'running' | 'finished' | 'failed' | 'cancelled';

export interface Task {
  id: string;
  type: string;
  status: TaskStatus;
  progress: number;
  created: string;
  updated: string;
  error?: string;
  bytes: TaskProgress;
  meta?: unknown;
}

// CopyMeta is the copy operation's plan, carried in a task's Meta field.
export interface CopyMeta {
  items: Array<{ src: string; dst: string }>;
  conflict: string;
}

// DeleteMeta is the delete operation's plan (the resolved source paths), carried
// in a task's Meta field so the label can count the selected items. It stays
// opaque to the client's task rendering; the engine only reads the paths. Local
// deletes carry `paths`; S3-aware deletes carry `items` (each with its storage
// kind), so both shapes are accepted.
export interface DeleteMeta {
  paths?: string[];
  items?: Array<{ path: string; kind?: string; isDir?: boolean }>;
}

// MoveMeta is the move operation's plan, carried in a task's Meta field so the
// label can count the selected items. It stays opaque to the client's task
// rendering; the engine only reads the items.
export interface MoveMeta {
  items: Array<{ src: string; dst: string }>;
}

// SearchMeta is the search operation's metadata, carried in a task's Meta field.
// It contains the current matches count.
export interface SearchMeta {
  matches: number;
}

// CompressMeta is the compress operation's plan, carried in a task's Meta field:
// the archive format, the resolved in-place destination, and the number of
// sources archived. It stays opaque to the client's task rendering.
export interface CompressMeta {
  format: string;
  dest: string;
  source: number;
}

// DecompressMeta is the decompress operation's plan, carried in a task's Meta
// field so the label can show the archive and its format. It stays opaque to the
// client's task rendering; the engine only reads the paths.
export interface DecompressMeta {
  format: string;
  archive: string;
  extractDir: string;
  into: string;
  windowPath: string;
}

export interface TaskListResponse {
  tasks: Task[];
}

export interface CopyResponse {
  taskID?: string;
}

export interface DeleteResponse {
  taskID?: string;
}

export interface MoveResponse {
  taskID?: string;
}

export interface CompressResponse {
  taskID?: string;
}

export interface DecompressResponse {
  taskID?: string;
}

// DownloadResponse is the one-token download issued by POST /api/downloads.
// The token is unguessable and single-use; the client then loads
// /downloads/{token}, which streams the bound file and consumes the token.
// The source path is only ever sent in the POST body, never in that URL, so
// the download endpoint can be confined server-side to its bound file.
export interface DownloadResponse {
  token?: string;
}

export interface CopyTaskRequest {
  paths: string[];
  dest: string;
  conflict: string;
}

export interface MoveTaskRequest {
  paths: string[];
  dest: string;
  conflict: string;
}

export interface CompressTaskRequest {
  paths: string[];
  format: string;
  compressionLevel?: number;
}

export interface DecompressTaskRequest {
  paths: string[];
  into: string;
  windowPath: string;
}

export interface TruncateTaskRequest {
  paths: string[];
  size: number;
}

// apiError carries a UI-facing message from the server's `{"error": ...}` body.
export class ApiError extends Error {
  override name = 'ApiError';
  constructor(message: string) {
    super(message);
  }
}

// postJSON sends a JSON request with the session cookie and decodes the JSON
// response. Both directory-listing endpoints are authenticated POSTs.
async function postJSON<T>(url: string, body: unknown): Promise<T> {
  const res = await fetch(url, {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `request failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as T;
}

// fetchListing lists the directory at path (confined to the allowed roots and
// S3 roots server-side). The path is sent as a typed reference in the JSON body.
// S3 entries arrive in typed form (key relative to the root's prefix + root
// name) and are rebuilt into the client's virtual `/s3/{root}/{key}` form so the
// tree and listing navigate uniformly.
export async function fetchListing(path: string): Promise<Listing> {
  const listing = await postJSON<Listing>('/api/fs', { path: toPathRef(path) });
  if (Array.isArray(listing.entries)) {
    listing.entries = listing.entries.map(retypeEntry);
  }
  return listing;
}

// retypeEntry rebuilds an S3 entry's client path from the server's typed form.
// Local entries (no rootType) pass through untouched.
function retypeEntry(e: Entry): Entry {
  if (e.rootType === 's3' && e.root) {
    return { ...e, path: virtualPath(e.root, e.path) };
  }
  return e;
}

// mkdirDirectory creates a directory named `name` directly inside `parent`
// (confined to the allowed roots server-side). The parent is sent as a typed
// reference. Returns the created path.
export async function mkdirDirectory(parent: string, name: string): Promise<string> {
  const res = await postJSON<{ path: string }>('/api/fs/mkdir', { parent: toPathRef(parent), name });
  return res.path;
}

// renameFile renames the given paths synchronously (confined to the allowed
// roots server-side). The first path is renamed to the exact `name` (each file
// keeping its own extension); subsequent paths get a " (N)" suffix, so a batch
// of three files becomes name, name (1), name (2). It rejects (never 409) the
// moment a target name already exists, leaving the selection untouched — the UI
// surfaces the message as an inline error, like a failed new-folder. Paths are
// sent as typed references; a rename must stay within one storage type.
export async function renameFile(paths: string[], name: string): Promise<void> {
  await postJSON<{ ok: boolean }>('/api/fs/rename', { paths: toPathRefs(paths), name });
}

// fetchInfo computes information (recursive size, file/dir counts, permissions,
// times) for the given paths. Each path must lie within the allowed roots;
// unresolvable paths are skipped by the server. Paths are sent as typed
// references and S3 results are rebuilt into the client's virtual path form.
export async function fetchInfo(paths: string[]): Promise<FileInfo[]> {
  const res = await postJSON<FileInfos>('/api/fs/info', { paths: toPathRefs(paths) });
  return res.items.map(retypeInfo);
}

// retypeInfo rebuilds an S3 info result's client path from the server's typed
// form. Local results pass through untouched.
function retypeInfo(info: FileInfo): FileInfo {
  if (info.rootType === 's3' && info.root) {
    return { ...info, path: virtualPath(info.root, info.path) };
  }
  return info;
}

// listTasks returns every tracked task, oldest first (matches GET /api/tasks).
export async function listTasks(): Promise<Task[]> {
  const res = await fetch('/api/tasks', { credentials: 'include' });
  if (!res.ok) {
    throw new ApiError(`could not list tasks (${res.status})`);
  }
  return (await res.json()).tasks;
}

// clearServerTasks permanently removes terminal tasks from the server's store so
// a page refresh does not restore tasks the user cleared from the panel. Running
// and queued tasks are left untouched. It returns the removed task ids.
export async function clearServerTasks(): Promise<string[]> {
  const res = await fetch('/api/tasks/clear', {
    method: 'POST',
    credentials: 'include'
  });
  if (!res.ok) {
    throw new ApiError(`could not clear tasks (${res.status})`);
  }
  return (await res.json()).cleared ?? [];
}

// submitCopy enqueues a copy task. It resolves to the server's response
// ({ taskID } on success). Destination collisions are resolved server-side by
// renaming, so the request never needs an overwrite decision and a 409 is never
// produced. It rejects on any other error. Paths and dest are client paths and
// are sent as typed references, so cross-type copies (local↔s3, s3↔s3) route
// correctly server-side.
export async function submitCopy(req: CopyTaskRequest): Promise<CopyResponse> {
  const res = await fetch('/api/copy', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, paths: toPathRefs(req.paths), dest: toPathRef(req.dest) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `copy failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as CopyResponse;
}

// submitDelete enqueues a delete task for the given paths. Delete is destructive
// and has no destination, so the request carries only paths; the client confirms
// before submitting. Paths are sent as typed references. It resolves to the
// server's response ({ taskID } on success) and rejects on any other error.
export async function submitDelete(paths: string[]): Promise<DeleteResponse> {
  const res = await fetch('/api/delete', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ paths: toPathRefs(paths) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `delete failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as DeleteResponse;
}

// submitMove enqueues a move task for `paths` into `dest`. A move overwrites any
// same-named item at the destination (no conflict handling, no 409), so the
// request carries a placeholder `conflict` that the server ignores. Paths and
// dest are sent as typed references, so cross-type moves route correctly. It
// resolves to the server's response ({ taskID } on success) and rejects on any
// other error.
export async function submitMove(req: MoveTaskRequest): Promise<MoveResponse> {
  const res = await fetch('/api/move', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, paths: toPathRefs(req.paths), dest: toPathRef(req.dest) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `move failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as MoveResponse;
}

// submitCompress enqueues a compress task for `paths` into the chosen `format`
// (zip, targz, tar). The archive is written in place by the server, renaming a
// colliding target instead of prompting, so the request carries no overwrite
// decision. It resolves to the server's response ({ taskID } on success) and
// rejects on any other error.
export async function submitCompress(req: CompressTaskRequest): Promise<CompressResponse> {
  const res = await fetch('/api/compress', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, paths: toPathRefs(req.paths) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `compress failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as CompressResponse;
}

// submitDecompress enqueues a decompress task for a single archive `paths` into
// the requested destination `into` ("", extract here, or an archive stem, extract
// into a sibling folder). The archive is opened read-only and its contents are
// extracted into a folder next to it; the request carries no overwrite decision
// because an existing destination folder is renamed server-side. It resolves to
// the server's response ({ taskID } on success) and rejects on any other error.
export async function submitDecompress(req: DecompressTaskRequest): Promise<DecompressResponse> {
  const res = await fetch('/api/decompress', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, paths: toPathRefs(req.paths) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `decompress failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as DecompressResponse;
}

// submitTruncate enqueues a truncate task for `paths` to the target `size` in bytes.
// Truncate only works on files (not directories). It resolves to the server's
// response ({ taskID } on success) and rejects on any other error.
export async function submitTruncate(req: TruncateTaskRequest): Promise<TruncateResponse> {
  const res = await fetch('/api/truncate', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req)
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `truncate failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as TruncateResponse;
}

// TruncateResponse is the response from the truncate operation.
export interface TruncateResponse {
  taskID?: string;
}

// ArchiveEntry represents a single file or folder inside an archive
export interface ArchiveEntry {
  name: string;
  size: number;
  isDir: boolean;
  modified: string;
}

// ArchiveInfo is the response from the archive info endpoint
export interface ArchiveInfo {
  path: string;
  name: string;
  format: string;
  archiveSize: number;
  estimatedSize: number;
  rootFiles: number;
  rootDirs: number;
  totalFiles: number;
  totalDirs: number;
  entries: ArchiveEntry[];
  truncated?: boolean;
}

// fetchArchiveInfo gets information about an archive file (zip, tar, tar.gz)
// including the list of files and folders at the root level, counts, and sizes.
export async function fetchArchiveInfo(path: string): Promise<ArchiveInfo> {
  const res = await postJSON<ArchiveInfo>('/api/fs/archive-info', { path });
  return res;
}

// --- Search ----------------------------------------------------------------
// Search is a tracked task (POST /api/search) that walks a folder recursively
// and streams each match over the SSE stream as a "search-result" event (see
// $lib/store/search). The request carries a name query and optional filters;
// dates are ISO-8601 timestamps (the client converts presets/pickers), sizes are
// in bytes (the client converts its unit selector), and MIME types may be exact
// ("application/pdf") or a wildcard ("image/*").
export interface SearchRequest {
  rootPath: string;
  query: string;
  mimeTypes?: string[];
  extensions?: string[];
  minSize?: number;
  maxSize?: number;
  createdAfter?: string;
  createdBefore?: string;
  modifiedAfter?: string;
  modifiedBefore?: string;
}

// SearchResultItem is one streamed match. It mirrors the server's ops.SearchResult.
export interface SearchResultItem {
  path: string;
  name: string;
  type: 'file' | 'dir';
  size: number;
  created: string;
  modified: string;
  mimeType?: string;
}

// SearchResponse is the server's reply to a submitted search ({ taskID }).
export interface SearchResponse {
  taskID?: string;
}

// SearchMeta is the search operation's plan, carried in a task's Meta field so
// the task label can show the query. It stays opaque to the client's task
// rendering; only Query/RootPath are read.
export interface SearchMeta {
  rootPath: string;
  query: string;
  mimeTypes?: string[];
  extensions?: string[];
  minSize?: number;
  maxSize?: number;
  createdAfter?: string;
  createdBefore?: string;
  modifiedAfter?: string;
  modifiedBefore?: string;
}

// submitSearch enqueues a search task and resolves to its task id. Matches are
// delivered separately over SSE, so this call only confirms the task started.
// The search root is sent as a typed reference (the server overrides the legacy
// rootPath string with it), so S3 roots search correctly.
export async function submitSearch(req: SearchRequest): Promise<SearchResponse> {
  const res = await fetch('/api/search', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, root: toPathRef(req.rootPath) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `search failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as SearchResponse;
}

// downloadFile requests a one-token download of a single source path (POST
// /api/downloads), returning the token. The caller then loads
// /downloads/{token}, which streams the file and consumes the token; the source
// path is only ever sent in this POST body, never in the download URL, so the
// streaming request can be confined server-side to the bound file.
export async function downloadFile(path: string): Promise<string> {
  const res = await postJSON<DownloadResponse>('/api/downloads', { paths: [path] });
  if (!res.token) {
    throw new ApiError('the server did not issue a download token');
  }
  return res.token;
}

// cancelTask asks the server to stop a queued or running task (POST
// /api/tasks/{id}/cancel).
export async function cancelTask(id: string): Promise<void> {
  await postJSON<{ cancelled: string }>(
    '/api/tasks/' + encodeURIComponent(id) + '/cancel',
    {}
  );
}

// previewFile requests a preview token for a single file path (POST
// /api/preview), returning the token. The caller then loads
// /preview/{token}, which streams the file; the source path is only ever
// sent in this POST body, never in the preview URL, so the streaming
// request can be confined server-side to the bound file. The path is sent
// as a typed reference, so S3 objects preview through the same endpoint.
// The token is reusable within its TTL (unlike download tokens which are
// consumed).
export async function previewFile(path: string): Promise<string> {
  const res = await postJSON<DownloadResponse>('/api/preview', { path: toPathRef(path) });
  if (!res.token) {
    throw new ApiError('the server did not issue a preview token');
  }
  return res.token;
}

// --- Upload (chunked + resumable) -------------------------------------------
// Upload sends selected files and directories recursively into a destination
// folder, chunked per file into fixed-size blobs, in a resumable session. A
// session is created (POST /api/uploads), chunks are ingested with PUT
// /api/uploads/{id}/chunk, the session status (GET) reports which chunks are
// present for resume, and DELETE aborts ingestion (chunks kept). Completion
// auto-triggers a tracked finalize op of type "upload"; the session id returned
// by createUpload is reused as the finalize task id from then on.

// UploadFile is one file in an upload manifest: its path relative to the upload
// root, its size in bytes, and the chunk count the client sliced it into
// (informational; the server recomputes it from size and chunk size).
export interface UploadFile {
  rel: string;
  size: number;
  chunks: number;
  // blob is the actual file content, present when the manifest was built from
  // live files (the picker or a drop). Uploads slice real bytes from it; it is
  // absent for purely metadata manifests (e.g. the in-window tree cache, or a
  // resumed session whose bytes live in localStorage), where the manager falls
  // back to the assembled `received` buffer instead.
  blob?: Blob;
}

// UploadManifest describes what an upload carries: the files (in manifest order)
// and the relative directory paths (including empty ones) to recreate at the
// destination on finalize.
export interface UploadManifest {
  files: UploadFile[];
  dirs: string[];
}

// UploadStatus is the resumable snapshot the server returns per session: chunk
// counts and totals let a client re-send only the chunks it has not yet sent.
export interface UploadStatus {
  chunkSize: number;
  totalChunks: number;
  receivedChunks: number;
  totalBytes: number;
  receivedBytes: number;
}

// UploadMeta is the finalize op's meta, carried in the "upload" task's Meta
// field: the phase flag ("finalizing") drives the staged-vs-copy task label and
// files counts the uploaded items.
export interface UploadMeta {
  staging: string;
  dest: string;
  phase: string;
  files: number;
}

export interface UploadResponse {
  taskID?: string;
}

// UploadChunkResponse is what a chunk ingest returns: normally the resumable
// status (so the client can resume), but once the final chunk completes the
// server enqueues the tracked finalize op and returns its taskID instead.
export type UploadChunkResponse = UploadStatus & { taskID?: string };

export interface CreateUploadRequest {
  dest: string;
  chunkSize: number;
  files: UploadFile[];
  dirs: string[];
}

// UploadConfig is the upload sizing the server advertises (GET /api/config):
// the fixed per-file chunk size the client must slice with, and the maximum
// number of chunks to upload at once across every file and session (a global
// limit that caps simultaneous upload requests in the browser). The client
// fetches this once at startup so the client and server agree on the chunk size
// (the server recomputes chunk counts from it) and stay within the concurrency
// limit that avoids resource-exhaustion upload failures.
// Also includes previewable file extensions for consistent client/server behavior.
export interface UploadConfig {
  uploadChunkSize: number;
  maxConcurrentChunkUploads: number;
  previewTextExtensions: string[];
  previewImageExtensions: string[];
  previewVideoExtensions: string[];
  theme: string;
}

// PreviewConfig holds the previewable file extensions from the server.
export interface PreviewConfig {
  textExtensions: Set<string>;
  imageExtensions: Set<string>;
  videoExtensions: Set<string>;
}

// DEFAULT_CHUNK_SIZE is the per-file chunk size the client uploads with when the
// server does not override it (4 MiB, matching the server default).
export const DEFAULT_CHUNK_SIZE = 4 << 20;

// Default preview extensions (fallback if server doesn't provide them).
// These match the server's built-in defaults.
export const DEFAULT_TEXT_EXTENSIONS = [
  'txt', 'md', 'log', 'json', 'yaml', 'yml', 'xml', 'csv',
  'html', 'htm', 'css', 'js', 'ts', 'jsx', 'tsx', 'mjs',
  'py', 'rs', 'go', 'java', 'c', 'cpp', 'h', 'hpp', 'cc', 'cxx',
  'sh', 'bash', 'zsh', 'fish',
  'toml', 'ini', 'cfg', 'conf', 'properties',
  'sql', 'php', 'rb', 'pl', 'lua', 'vim',
  'dockerfile', 'gitignore', 'gitattributes', 'editorconfig',
  'env', 'env.example', 'eslintrc', 'prettierrc', 'babelrc', 'stylelintrc',
  'markdown', 'rst', 'tex', 'adoc', 'asciidoc',
];

export const DEFAULT_IMAGE_EXTENSIONS = [
  'jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg',
  'tif', 'tiff', 'ico', 'heic', 'avif', 'jxl',
];

export const DEFAULT_VIDEO_EXTENSIONS = [
  'mp4', 'webm', 'ogg', 'mov', 'mkv', 'avi', 'm4v', 'mpg', 'mpeg', '3gp', 'flv', 'wmv',
];

// chunkCountForFile returns the number of fixed-size chunks a file needs at
// `chunkSize`. A non-empty chunk size always yields at least one chunk, so even
// a zero-byte file is uploaded as a single empty chunk.
export function chunkCountForFile(size: number, chunkSize: number): number {
  if (chunkSize <= 0) return 1;
  const n = Math.ceil(size / chunkSize);
  return Math.max(1, n);
}

// createUpload starts a resumable upload session into `dest`. The destination is
// sent as a typed reference, so uploads into an S3 root finalize correctly. It
// resolves to the server's response ({ taskID } on success) and rejects on any
// other error. The taskID is the session id, reused as the finalize task id once
// ingestion completes.
export async function createUpload(req: CreateUploadRequest): Promise<UploadResponse> {
  const res = await fetch('/api/uploads', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...req, dest: toPathRef(req.dest) })
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `upload failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as UploadResponse;
}

// uploadChunk ingests one chunk for the session. `blob` is the sliced chunk
// (its byte length must equal chunkSize, or be the trailing partial chunk). It
// resolves to the server's resumable status after the write.
export async function uploadChunk(
  taskID: string,
  fileIdx: number,
  chunkIdx: number,
  blob: Blob
): Promise<UploadChunkResponse> {
  const res = await fetch(
    `/api/uploads/${encodeURIComponent(taskID)}/chunk?file=${fileIdx}&index=${chunkIdx}`,
    {
      method: 'PUT',
      credentials: 'include',
      body: blob
    }
  );
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `chunk upload failed (${res.status})`;
    throw new ApiError(message);
  }
  if (res.status === 200 || res.status === 202) {
    return (await res.json()) as UploadStatus;
  }
  return { chunkSize: 0, totalChunks: 0, receivedChunks: 0, totalBytes: 0, receivedBytes: 0 };
}

// getUploadStatus returns the resumable snapshot for a session so a client can
// determine which chunks remain to be sent.
export async function getUploadStatus(taskID: string): Promise<UploadStatus> {
  const res = await fetch(`/api/uploads/${encodeURIComponent(taskID)}`, {
    credentials: 'include'
  });
  if (!res.ok) {
    throw new ApiError(`upload status failed (${res.status})`);
  }
  return (await res.json()) as UploadStatus;
}

// cancelUpload aborts ingestion for a session. Chunks already received are kept
// (the upload stays resumable); the staging dir and session are reclaimed only
// after the server's age threshold.
export async function cancelUpload(taskID: string): Promise<void> {
  const res = await fetch(`/api/uploads/${encodeURIComponent(taskID)}`, {
    method: 'DELETE',
    credentials: 'include'
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `upload cancel failed (${res.status})`;
    throw new ApiError(message);
  }
}

// resumeUpload clears a cancelled session's abort flag so the client can continue
// sending the missing chunks (resume after abort). Chunks already received are
// kept, so the upload resumes from where it left off. It resolves to the resumable
// status and rejects when the session no longer exists (already finalized/swept).
export async function resumeUpload(taskID: string): Promise<UploadStatus> {
  const res = await fetch(`/api/uploads/${encodeURIComponent(taskID)}/resume`, {
    method: 'POST',
    credentials: 'include'
  });
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
    const message =
      typeof payload.error === 'string' && payload.error
        ? payload.error
        : `upload resume failed (${res.status})`;
    throw new ApiError(message);
  }
  return (await res.json()) as UploadStatus;
}

// fetchUploadConfig returns the upload sizing the server wants the client to use:
// the fixed per-file chunk size and the maximum number of chunks to upload at
// once, plus the previewable file extensions. Values fall back to the client
// defaults when the server omits them, so a missing endpoint never breaks uploads.
export async function fetchUploadConfig(): Promise<UploadConfig> {
  const res = await fetch('/api/config', { credentials: 'include' });
  if (!res.ok) {
    throw new ApiError(`could not load upload config (${res.status})`);
  }
  const data = (await res.json()) as {
    uploadChunkSize?: number;
    maxConcurrentChunkUploads?: number;
    previewTextExtensions?: string[];
    previewImageExtensions?: string[];
    previewVideoExtensions?: string[];
    theme?: string;
  };
  const chunkSize =
    typeof data.uploadChunkSize === 'number' && data.uploadChunkSize > 0
      ? data.uploadChunkSize
      : DEFAULT_CHUNK_SIZE;
  const maxConcurrent =
    typeof data.maxConcurrentChunkUploads === 'number' && data.maxConcurrentChunkUploads > 0
      ? data.maxConcurrentChunkUploads
      : 1;
  return {
    uploadChunkSize: chunkSize,
    maxConcurrentChunkUploads: maxConcurrent,
    previewTextExtensions: data.previewTextExtensions ?? DEFAULT_TEXT_EXTENSIONS,
    previewImageExtensions: data.previewImageExtensions ?? DEFAULT_IMAGE_EXTENSIONS,
    previewVideoExtensions: data.previewVideoExtensions ?? DEFAULT_VIDEO_EXTENSIONS,
    theme: data.theme ?? 'indigo',
  };
}

// getPreviewConfig returns the previewable file extensions as Sets for efficient
// lookup. Falls back to built-in defaults if the server doesn't provide them.
export function getPreviewConfig(config: UploadConfig): PreviewConfig {
  return {
    textExtensions: new Set(config.previewTextExtensions.map(e => e.toLowerCase())),
    imageExtensions: new Set(config.previewImageExtensions.map(e => e.toLowerCase())),
    videoExtensions: new Set(config.previewVideoExtensions.map(e => e.toLowerCase())),
  };
}

// isTextFile checks if a file is a text file by extension using the preview config.
export function isTextFile(name: string, previewConfig: PreviewConfig): boolean {
  const ext = name.toLowerCase().split('.').pop() ?? '';
  return previewConfig.textExtensions.has(ext);
}

// isImageFile checks if a file is an image file by extension using the preview config.
export function isImageFile(name: string, previewConfig: PreviewConfig): boolean {
  const ext = name.toLowerCase().split('.').pop() ?? '';
  return previewConfig.imageExtensions.has(ext);
}

// isVideoFile checks if a file is a video file by extension using the preview config.
export function isVideoFile(name: string, previewConfig: PreviewConfig): boolean {
  const ext = name.toLowerCase().split('.').pop() ?? '';
  return previewConfig.videoExtensions.has(ext);
}

// isPreviewableFile checks if a file is previewable (text, image, or video) using the preview config.
export function isPreviewableFile(name: string, previewConfig: PreviewConfig): boolean {
  return isTextFile(name, previewConfig) || isImageFile(name, previewConfig) || isVideoFile(name, previewConfig);
}
