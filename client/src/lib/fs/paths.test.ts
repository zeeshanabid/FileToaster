import { describe, it, expect } from 'vitest';
import {
  S3_PREFIX,
  isS3Path,
  parseS3Path,
  joinS3Path,
  dirname,
  basename,
  isWithin,
  relativeUnder,
  joinPath
} from '$lib/fs/paths';

describe('isS3Path', () => {
  it('detects the /s3/ prefix', () => {
    expect(isS3Path('/s3/mybucket')).toBe(true);
    expect(isS3Path('/s3/mybucket/dir/a.txt')).toBe(true);
  });
  it('rejects local and near-miss paths', () => {
    expect(isS3Path('/data/documents')).toBe(false);
    expect(isS3Path('/s3')).toBe(false);
    expect(isS3Path('s3/mybucket')).toBe(false);
    expect(isS3Path('/S3/mybucket')).toBe(false);
    expect(isS3Path('')).toBe(false);
  });
});

describe('parseS3Path', () => {
  it('splits a root into name and empty key', () => {
    expect(parseS3Path('/s3/mybucket')).toEqual({ root: 'mybucket', key: '' });
  });
  it('splits a nested key', () => {
    expect(parseS3Path('/s3/mybucket/dir/sub/a.txt')).toEqual({
      root: 'mybucket',
      key: 'dir/sub/a.txt'
    });
  });
  it('returns null for non-S3 paths', () => {
    expect(parseS3Path('/data/docs')).toBeNull();
    expect(parseS3Path('/s3')).toBeNull();
  });
  it('returns null when no root name is present', () => {
    expect(parseS3Path('/s3/')).toBeNull();
    expect(parseS3Path('/s3')).toBeNull();
  });
  it('rejects traversal in the key', () => {
    expect(parseS3Path('/s3/mybucket/../secret')).toBeNull();
    expect(parseS3Path('/s3/mybucket/dir/../../x')).toBeNull();
  });
  it('rejects a traversal root name', () => {
    expect(parseS3Path('/s3/../x')).toBeNull();
  });
});

describe('joinS3Path', () => {
  it('joins a child without doubling the separator', () => {
    expect(joinS3Path('/s3/mybucket/dir', 'a.txt')).toBe('/s3/mybucket/dir/a.txt');
    expect(joinS3Path('/s3/mybucket/dir/', 'a.txt')).toBe('/s3/mybucket/dir/a.txt');
  });
  it('rejects a traversal name and leaves the directory unchanged', () => {
    expect(joinS3Path('/s3/mybucket/dir', '../x')).toBe('/s3/mybucket/dir');
    expect(joinS3Path('/s3/mybucket/dir', 'a/../../b')).toBe('/s3/mybucket/dir');
  });
});

describe('dirname (S3-aware)', () => {
  it('returns the enclosing directory for a nested key', () => {
    expect(dirname('/s3/mybucket/dir/a.txt')).toBe('/s3/mybucket/dir');
    expect(dirname('/s3/mybucket/a.txt')).toBe('/s3/mybucket');
  });
  it('clamps at the root instead of escaping to /s3', () => {
    expect(dirname('/s3/mybucket')).toBe('/s3/mybucket');
  });
  it('keeps local behavior for absolute paths', () => {
    expect(dirname('/data/documents')).toBe('/data');
    expect(dirname('/data')).toBe('/');
  });
});

describe('basename (S3-aware)', () => {
  it('returns the final segment of an S3 path', () => {
    expect(basename('/s3/mybucket/dir/a.txt')).toBe('a.txt');
    expect(basename('/s3/mybucket/dir')).toBe('dir');
  });
});

describe('containment helpers with S3 paths', () => {
  it('isWithin matches nested S3 paths', () => {
    expect(isWithin('/s3/mybucket/dir/a.txt', '/s3/mybucket')).toBe(true);
    expect(isWithin('/s3/mybucket', '/s3/mybucket')).toBe(true);
    expect(isWithin('/s3/other/a.txt', '/s3/mybucket')).toBe(false);
  });
  it('relativeUnder strips the root prefix', () => {
    expect(relativeUnder('/s3/mybucket/dir/a.txt', '/s3/mybucket')).toBe('dir/a.txt');
    expect(relativeUnder('/s3/mybucket', '/s3/mybucket')).toBe('');
    expect(relativeUnder('/s3/other', '/s3/mybucket')).toBeNull();
  });
  it('joinPath works on S3 directories', () => {
    expect(joinPath('/s3/mybucket/dir', 'a.txt')).toBe('/s3/mybucket/dir/a.txt');
  });
});

describe('S3_PREFIX', () => {
  it('is the canonical virtual prefix', () => {
    expect(S3_PREFIX).toBe('/s3/');
  });
});