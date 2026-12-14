import { describe, it, expect, vi, beforeEach } from 'vitest';
import type { UploadConfig } from '$lib/fs/api';

// The config endpoint is auth-gated on the server (GET /api/config is wrapped in
// auth.Middleware), so loadServerConfig is only exercised here through the API
// client; the module under test orchestrates the api, upload manager, theme, and
// preview stores, all mocked so the assertions stay focused on that wiring.
vi.mock('$lib/fs/api', () => ({
  fetchUploadConfig: vi.fn(),
  getPreviewConfig: vi.fn((config: unknown) => config)
}));

vi.mock('$lib/fs/upload', () => ({
  uploadManager: { configure: vi.fn() }
}));

vi.mock('$lib/store/theme', () => ({
  initializeTheme: vi.fn()
}));

vi.mock('$lib/store/preview', () => ({
  setPreviewConfig: vi.fn()
}));

import { fetchUploadConfig, getPreviewConfig } from '$lib/fs/api';
import { uploadManager } from '$lib/fs/upload';
import { initializeTheme } from '$lib/store/theme';
import { setPreviewConfig } from '$lib/store/preview';
import { loadServerConfig } from './serverconfig';

function serverConfig(overrides: Partial<UploadConfig> = {}): UploadConfig {
  return {
    uploadChunkSize: 4 << 20,
    maxConcurrentChunkUploads: 4,
    previewTextExtensions: ['txt', 'md'],
    previewImageExtensions: ['png'],
    previewVideoExtensions: ['mp4'],
    theme: 'indigo',
    ...overrides
  };
}

describe('loadServerConfig', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('applies the server config to the upload manager, theme, and preview stores', async () => {
    vi.mocked(fetchUploadConfig).mockResolvedValue(
      serverConfig({ uploadChunkSize: 8 << 20, maxConcurrentChunkUploads: 2, theme: 'mint' })
    );

    await loadServerConfig();

    expect(fetchUploadConfig).toHaveBeenCalledTimes(1);
    expect(uploadManager.configure).toHaveBeenCalledTimes(1);
    expect(uploadManager.configure).toHaveBeenCalledWith({ chunkSize: 8 << 20, maxConcurrent: 2 });
    expect(initializeTheme).toHaveBeenCalledTimes(1);
    expect(initializeTheme).toHaveBeenCalledWith('mint');
    expect(getPreviewConfig).toHaveBeenCalledTimes(1);
    expect(setPreviewConfig).toHaveBeenCalledTimes(1);
  });

  it('swallows fetch failures and leaves every store untouched', async () => {
    // A 401 (e.g. the session expired before the config was read) or an
    // unreachable server must never break the app: the upload manager keeps its
    // built-in defaults and nothing is applied.
    vi.mocked(fetchUploadConfig).mockRejectedValue(new Error('could not load upload config (401)'));

    await expect(loadServerConfig()).resolves.toBeUndefined();

    expect(uploadManager.configure).not.toHaveBeenCalled();
    expect(initializeTheme).not.toHaveBeenCalled();
    expect(setPreviewConfig).not.toHaveBeenCalled();
  });
});