// Path helpers shared by the folder tree, window navigation, and the windows
// store. They exist because naive `root + '/'` comparisons break when the
// configured root is the filesystem root: `'/' + '/'` is `'//'`, which matches
// no absolute path, so every containment check and chain build below `/` fails
// silently (clicks in the tree stop opening folders and deep jumps no-op).
//
// S3 roots use a virtual path form `/s3/{root}/{key}` that mirrors the local
// absolute-path form, so the same helpers work for both. The `/s3/` prefix is
// the only marker the client needs; the server-facing typed reference is built
// from it in `refs.ts`.

// S3_PREFIX marks a virtual path as belonging to an S3 root. Uses a double-underscore
// prefix to avoid collision with local filesystem paths that might start with /s3/.
export const S3_PREFIX = '/__s3__/';

// isS3Path reports whether a client path denotes an object inside an S3 root.
export function isS3Path(p: string): boolean {
  return typeof p === 'string' && p.startsWith(S3_PREFIX);
}

// hasTraversal reports whether a slash-separated key tries to climb out with a
// ".." segment. S3 keys have no parent directories, so any ".." is an escape
// attempt and is rejected rather than cleaned away.
function hasTraversal(key: string): boolean {
  return key.split('/').some((seg) => seg === '..');
}

// parseS3Path splits a virtual S3 path `/s3/{root}/{key}` into its root name and
// the key relative to the root's prefix. The root itself (`/s3/{root}`) yields
// an empty key. Returns null for non-S3 paths, paths that name no root, or keys
// that carry a ".." traversal segment (rejected, never normalized).
export function parseS3Path(p: string): { root: string; key: string } | null {
  if (!isS3Path(p)) return null;
  const rest = p.slice(S3_PREFIX.length);
  const slash = rest.indexOf('/');
  const root = slash === -1 ? rest : rest.slice(0, slash);
  const key = slash === -1 ? '' : rest.slice(slash + 1);
  if (root === '' || root === '..') return null;
  if (hasTraversal(key)) return null;
  return { root, key };
}

// normalizePath trims redundant trailing slashes, keeping "/" itself intact.
function normalizePath(p: string): string {
  if (p === '') return p;
  const trimmed = p.replace(/\/+$/, '');
  return trimmed === '' ? '/' : trimmed;
}

// isWithin reports whether `path` is `root` itself or nested under it. Both
// sides are normalized so "/" and a trailing slash on the root are handled.
export function isWithin(path: string, root: string): boolean {
  const target = normalizePath(path);
  const base = normalizePath(root);
  if (target === base) return true;
  if (base === '/') return target.startsWith('/');
  return target.startsWith(base + '/');
}

// relativeUnder returns `path` relative to `root` (empty when equal), or null
// when `path` is not inside `root`. The filesystem root yields no leading slash
// so the result splits cleanly into path segments.
export function relativeUnder(path: string, root: string): string | null {
  const target = normalizePath(path);
  const base = normalizePath(root);
  if (target === base) return '';
  if (base === '/') {
    return target.startsWith('/') ? target.replace(/^\/+/, '') : null;
  }
  return target.startsWith(base + '/') ? target.slice(base.length + 1) : null;
}

// joinPath appends a child name to a directory without doubling the separator.
export function joinPath(dir: string, name: string): string {
  return dir.endsWith('/') ? dir + name : dir + '/' + name;
}

// basename returns the final path segment. It keeps the filesystem root as "/"
// and, unlike `p.slice(p.lastIndexOf('/') + 1)` guarded by `i <= 0`, does not
// return the whole path for a direct child of "/" (e.g. "/data").
export function basename(p: string): string {
  if (p === '/') return p;
  const trimmed = normalizePath(p);
  const i = trimmed.lastIndexOf('/');
  return i < 0 ? trimmed : trimmed.slice(i + 1);
}

// joinS3Path appends a child name to an S3 directory key without doubling the
// separator. A name carrying a ".." segment is a traversal attempt and is
// rejected: the directory is returned unchanged rather than building an
// escaping key.
export function joinS3Path(dir: string, name: string): string {
  if (hasTraversal(name)) return dir;
  return joinPath(dir, name);
}

// dirname returns the parent directory of a path. For S3 virtual paths it never
// climbs above the root: the parent of `/__s3__/{root}` is the root itself (there is
// no "/__s3__" level to escape to), while a child returns its enclosing directory.
export function dirname(p: string): string {
  if (isS3Path(p)) {
    const trimmed = normalizePath(p);
    const i = trimmed.lastIndexOf('/');
    if (i <= 0) return trimmed;
    const parent = trimmed.slice(0, i);
    // `/__s3__/{root}` has its last slash right after "/__s3__"; climbing further would
    // escape the root, so clamp at the root itself.
    if (parent === '/__s3__') return trimmed;
    return parent;
  }
  const i = p.lastIndexOf('/');
  return i <= 0 ? '/' : p.slice(0, i);
}
