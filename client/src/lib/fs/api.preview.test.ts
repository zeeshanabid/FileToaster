import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { previewFile } from '$lib/fs/api';

// previewFile POSTs the path as a typed reference so local and S3 files route
// through the same /api/preview endpoint. These tests pin the wire format.
describe('previewFile', () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ token: 'tok-123' })
    });
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function postedBody(): unknown {
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(init.method).toBe('POST');
    return JSON.parse(init.body as string);
  }

  it('sends a local path as a local typed reference', async () => {
    const token = await previewFile('/root/docs/notes.txt');
    expect(token).toBe('tok-123');
    expect(postedBody()).toEqual({ path: { type: 'local', path: '/root/docs/notes.txt' } });
  });

  it('sends an s3 virtual path as an s3 typed reference', async () => {
    const token = await previewFile('/__s3__/mybucket/media/clip.mp4');
    expect(token).toBe('tok-123');
    expect(postedBody()).toEqual({
      path: { type: 's3', root: 'mybucket', path: 'media/clip.mp4' }
    });
  });

  it('rejects when the server issues no token', async () => {
    fetchMock.mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({})
    });
    await expect(previewFile('/root/a.txt')).rejects.toThrow(/preview token/);
  });
});