// Typed path references (PathRef) are the wire form the server uses to address
// a location: every source/destination path names its storage type explicitly
// ("local" or "s3") instead of relying on a path prefix. This module converts
// the client's string path form (absolute local paths, or `/__s3__/{root}/{key}`
// virtual paths) into those typed references, and back.
//
// The server also accepts a bare JSON string as a local path, so local refs are
// sent as objects for symmetry; S3 refs always carry the root name plus the key
// relative to the root's prefix (never the virtual `/__s3__/...` form, which is
// server-internal).

import { isS3Path, parseS3Path, S3_PREFIX } from '$lib/fs/paths';

export type PathRefType = 'local' | 's3';

// PathRef is one typed path reference matching the server's pathref package.
export interface PathRef {
  type?: PathRefType;
  path: string;
  root?: string;
}

// toPathRef converts a client path into a typed reference. An S3 virtual path
// becomes { type: 's3', root, path } (the key relative to the root's prefix);
// anything else is treated as a local absolute path. An S3 path that fails to
// parse (no root, or a ".." traversal) is rejected with an empty-path error the
// caller surfaces, rather than silently mis-routing.
export function toPathRef(p: string): PathRef {
  if (isS3Path(p)) {
    const parsed = parseS3Path(p);
    if (!parsed) {
      throw new Error(`invalid s3 path: ${p}`);
    }
    return { type: 's3', root: parsed.root, path: parsed.key };
  }
  return { type: 'local', path: p };
}

// toPathRefs converts a list of client paths into typed references.
export function toPathRefs(paths: string[]): PathRef[] {
  return paths.map(toPathRef);
}

// virtualPath rebuilds the client-side virtual path for an S3 entry the server
// returned in typed form: a key relative to the root's prefix plus the root
// name. The root itself (empty key) yields `/__s3__/{root}`.
export function virtualPath(root: string, key: string): string {
  const trimmed = key.replace(/^\/+|\/+$/g, '');
  return trimmed === '' ? `${S3_PREFIX}${root}` : `${S3_PREFIX}${root}/${trimmed}`;
}