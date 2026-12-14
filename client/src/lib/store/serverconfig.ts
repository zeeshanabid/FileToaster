import { fetchUploadConfig, getPreviewConfig } from '$lib/fs/api';
import { uploadManager } from '$lib/fs/upload';
import { initializeTheme } from '$lib/store/theme';
import { setPreviewConfig } from '$lib/store/preview';

// loadServerConfig reads the server's upload sizing, theme, and previewable
// extension lists from GET /api/config and applies them to the upload manager,
// the theme store, and the preview store.
//
// GET /api/config is auth-gated (wrapped in auth.Middleware on the server), so
// this must only be called once a session exists — after a successful login or
// after the initial session check succeeds. Calling it before login would fail
// with 401; by design the endpoint must never disclose application data to
// unauthenticated clients.
//
// A failed fetch is swallowed: the upload manager keeps its built-in defaults,
// so a missing or unreachable config never breaks the app.
export async function loadServerConfig(): Promise<void> {
  try {
    const {
      uploadChunkSize,
      maxConcurrentChunkUploads,
      previewTextExtensions,
      previewImageExtensions,
      previewVideoExtensions,
      theme
    } = await fetchUploadConfig();
    // Configure the shared UploadManager so file slicing and the global
    // concurrency limit match the server (and stay within the limits that avoid
    // upload failures).
    uploadManager.configure({
      chunkSize: uploadChunkSize,
      maxConcurrent: maxConcurrentChunkUploads
    });
    // Initialize the theme from the server config.
    initializeTheme(theme);
    // Set the preview config for file type checking across components.
    setPreviewConfig(
      getPreviewConfig({
        uploadChunkSize,
        maxConcurrentChunkUploads,
        previewTextExtensions,
        previewImageExtensions,
        previewVideoExtensions,
        theme
      })
    );
  } catch {
    // A missing/unreachable config falls back to the manager defaults.
  }
}