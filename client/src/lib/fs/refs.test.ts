import { describe, it, expect } from 'vitest';
import { toPathRef, toPathRefs, virtualPath } from '$lib/fs/refs';

describe('toPathRef', () => {
  it('converts a local path to a local reference', () => {
    expect(toPathRef('/data/documents')).toEqual({ type: 'local', path: '/data/documents' });
  });
  it('converts an S3 virtual path to an s3 reference', () => {
    expect(toPathRef('/__s3__/mybucket/dir/a.txt')).toEqual({
      type: 's3',
      root: 'mybucket',
      path: 'dir/a.txt'
    });
  });
  it('converts the S3 root itself to an empty key', () => {
    expect(toPathRef('/__s3__/mybucket')).toEqual({ type: 's3', root: 'mybucket', path: '' });
  });
  it('throws on an S3 path with traversal', () => {
    expect(() => toPathRef('/__s3__/mybucket/../secret')).toThrow(/invalid s3 path/);
  });
  it('throws on an S3 path with no root', () => {
    expect(() => toPathRef('/__s3__/')).toThrow(/invalid s3 path/);
  });
});

describe('toPathRefs', () => {
  it('converts each path, preserving order', () => {
    expect(toPathRefs(['/data/a', '/__s3__/b/c'])).toEqual([
      { type: 'local', path: '/data/a' },
      { type: 's3', root: 'b', path: 'c' }
    ]);
  });
  it('converts an empty list to an empty list', () => {
    expect(toPathRefs([])).toEqual([]);
  });
});

describe('virtualPath', () => {
  it('rebuilds a nested virtual path', () => {
    expect(virtualPath('mybucket', 'dir/a.txt')).toBe('/__s3__/mybucket/dir/a.txt');
  });
  it('rebuilds the root for an empty key', () => {
    expect(virtualPath('mybucket', '')).toBe('/__s3__/mybucket');
  });
  it('trims stray leading/trailing slashes from the key', () => {
    expect(virtualPath('mybucket', '/dir/')).toBe('/__s3__/mybucket/dir');
  });
  it('round-trips with toPathRef', () => {
    const ref = toPathRef('/__s3__/mybucket/dir/a.txt');
    expect(virtualPath(ref.root!, ref.path)).toBe('/__s3__/mybucket/dir/a.txt');
  });
});