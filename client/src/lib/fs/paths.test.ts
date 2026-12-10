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
    expect(isS3Path('/__s3__/mybucket')).toBe(true);
    expect(isS3Path('/__s3__/mybucket/dir/a.txt')).toBe(true);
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
    expect(parseS3Path('/__s3__/mybucket')).toEqual({ root: 'mybucket', key: '' });
  });
  it('splits a nested key', () => {
    expect(parseS3Path('/__s3__/mybucket/dir/sub/a.txt')).toEqual({
      root: 'mybucket',
      key: 'dir/sub/a.txt'
    });
  });
  it('returns null for non-S3 paths', () => {
    expect(parseS3Path('/data/docs')).toBeNull();
    expect(parseS3Path('/s3')).toBeNull();
  });
  it('returns null when no root name is present', () => {
    expect(parseS3Path('/__s3__/')).toBeNull();
    expect(parseS3Path('/s3')).toBeNull();
  });
  it('rejects traversal in the key', () => {
    expect(parseS3Path('/__s3__/mybucket/../secret')).toBeNull();
    expect(parseS3Path('/__s3__/mybucket/dir/../../x')).toBeNull();
  });
  it('rejects a traversal root name', () => {
    expect(parseS3Path('/__s3__/../x')).toBeNull();
  });
});

describe('joinS3Path', () => {
  it('joins a child without doubling the separator', () => {
    expect(joinS3Path('/__s3__/mybucket/dir', 'a.txt')).toBe('/__s3__/mybucket/dir/a.txt');
    expect(joinS3Path('/__s3__/mybucket/dir/', 'a.txt')).toBe('/__s3__/mybucket/dir/a.txt');
  });
  it('rejects a traversal name and leaves the directory unchanged', () => {
    expect(joinS3Path('/__s3__/mybucket/dir', '../x')).toBe('/__s3__/mybucket/dir');
    expect(joinS3Path('/__s3__/mybucket/dir', 'a/../../b')).toBe('/__s3__/mybucket/dir');
  });
});

describe('dirname (S3-aware)', () => {
  it('returns the enclosing directory for a nested key', () => {
    expect(dirname('/__s3__/mybucket/dir/a.txt')).toBe('/__s3__/mybucket/dir');
    expect(dirname('/__s3__/mybucket/a.txt')).toBe('/__s3__/mybucket');
  });
  it('clamps at the root instead of escaping to /s3', () => {
    expect(dirname('/__s3__/mybucket')).toBe('/__s3__/mybucket');
  });
  it('keeps local behavior for absolute paths', () => {
    expect(dirname('/data/documents')).toBe('/data');
    expect(dirname('/data')).toBe('/');
  });
});

describe('basename (S3-aware)', () => {
  it('returns the final segment of an S3 path', () => {
    expect(basename('/__s3__/mybucket/dir/a.txt')).toBe('a.txt');
    expect(basename('/__s3__/mybucket/dir')).toBe('dir');
  });
});

describe('containment helpers with S3 paths', () => {
  it('isWithin matches nested S3 paths', () => {
    expect(isWithin('/__s3__/mybucket/dir/a.txt', '/__s3__/mybucket')).toBe(true);
    expect(isWithin('/__s3__/mybucket', '/__s3__/mybucket')).toBe(true);
    expect(isWithin('/__s3__/other/a.txt', '/__s3__/mybucket')).toBe(false);
  });
  it('relativeUnder strips the root prefix', () => {
    expect(relativeUnder('/__s3__/mybucket/dir/a.txt', '/__s3__/mybucket')).toBe('dir/a.txt');
    expect(relativeUnder('/__s3__/mybucket', '/__s3__/mybucket')).toBe('');
    expect(relativeUnder('/__s3__/other', '/__s3__/mybucket')).toBeNull();
  });
  it('joinPath works on S3 directories', () => {
    expect(joinPath('/__s3__/mybucket/dir', 'a.txt')).toBe('/__s3__/mybucket/dir/a.txt');
  });
});

describe('S3_PREFIX', () => {
  it('is the canonical virtual prefix', () => {
    expect(S3_PREFIX).toBe('/__s3__/');
  });
});