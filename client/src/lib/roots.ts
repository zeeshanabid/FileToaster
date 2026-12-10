// A root is a top-level folder shown on the desktop. Local roots come from the
// server config's `allowed_paths` and S3-compatible roots from
// `s3_compatible_roots`; this module fetches both from `POST /api/fs/roots`. The
// POC hardcoded a demo list — that fallback is kept so the desktop still renders
// if the server is unreachable.
//
// Each root carries a `type` ('local' | 's3') so the UI can render a distinguishing
// marker and gate operations the storage type does not support. S3 roots use the
// virtual path form `/__s3__/{name}` as their `path`/`id`; operations on them are
// routed by the API layer (see `fs/refs.ts`).
export type RootType = 'local' | 's3';

export interface Root {
  id: string;
  name: string;
  path: string;
  type: RootType;
  // S3 roots only: the bucket backing the root (informational).
  bucket?: string;
}

interface ServerRoot {
  name: string;
  path: string;
}

interface ServerS3Root {
  name: string;
  bucket: string;
}

// s3RootPath builds the virtual path for an S3 root: `/__s3__/{name}`.
export function s3RootPath(name: string): string {
  return `/__s3__/${name}`;
}

export const ROOTS: Root[] = [
  { id: 'documents', name: 'Documents', path: '/data/documents', type: 'local' },
  { id: 'photos', name: 'Photos', path: '/data/photos', type: 'local' },
  { id: 'downloads', name: 'Downloads', path: '/data/downloads', type: 'local' },
  { id: 'share', name: 'Shared', path: '/data/share', type: 'local' },
  { id: 'media', name: 'Media', path: '/data/media', type: 'local' },
  { id: '/__s3__/demo-bucket', name: 'Demo Bucket', path: '/__s3__/demo-bucket', type: 's3', bucket: 'demo-bucket' }
];

let cachedRoots: Root[] | null = null;
let fetchPromise: Promise<Root[]> | null = null;

export function clearRootsCache() {
  cachedRoots = null;
  fetchPromise = null;
}

// fetchRoots returns the configured allowed paths and S3 roots. Local entries are
// keyed by their path; S3 entries by their virtual path `/s3/{name}` so multiple
// icons never collide. Sent as an authenticated POST; on network failure it
// rejects; callers decide whether to fall back to demo data. Results are cached so
// multiple callers share one request.
export async function fetchRoots(): Promise<Root[]> {
  if (cachedRoots) return cachedRoots;
  if (fetchPromise) return fetchPromise;

  fetchPromise = (async () => {
    const res = await fetch('/api/fs/roots', {
      method: 'POST',
      credentials: 'include',
    });
    if (!res.ok) {
      throw new Error(`failed to load folders (${res.status})`);
    }
    const body = (await res.json().catch(() => ({}))) as {
      allowed_paths?: ServerRoot[];
      s3_roots?: ServerS3Root[];
    };
    const local = Array.isArray(body.allowed_paths) ? body.allowed_paths : [];
    const s3 = Array.isArray(body.s3_roots) ? body.s3_roots : [];
    const roots: Root[] = local.map((r) => ({
      id: r.path,
      name: r.name,
      path: r.path,
      type: 'local' as const
    }));
    for (const r of s3) {
      const name = (r.name ?? '').trim();
      if (!name) continue;
      const path = s3RootPath(name);
      roots.push({ id: path, name, path, type: 's3', bucket: r.bucket });
    }
    cachedRoots = roots;
    return cachedRoots;
  })();

  return fetchPromise;
}
