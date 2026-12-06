<script lang="ts">
  import '../app.css';
  import { browser } from '$app/environment';
  import { onMount, onDestroy } from 'svelte';
  import Login from '$lib/components/Login.svelte';
  import Desktop from '$lib/components/Desktop.svelte';
  import Taskbar from '$lib/components/Taskbar.svelte';
  import Window from '$lib/components/Window.svelte';
  import PreviewWindow from '$lib/components/PreviewWindow.svelte';
  import TextPreviewWindow from '$lib/components/TextPreviewWindow.svelte';
  import ChangePassword from '$lib/components/ChangePassword.svelte';
  import ShortcutsOverlay from '$lib/components/ShortcutsOverlay.svelte';
  import { windows } from '$lib/store/windows';
  import { auth, login, checkSession } from '$lib/store/auth';
  import { uploadManager } from '$lib/fs/upload';
  import { fetchUploadConfig, getPreviewConfig } from '$lib/fs/api';
  import { setPreviewConfig } from '$lib/store/preview';
  import { cancelAllRunningSearches } from '$lib/store/search';
  import { showTaskToast } from '$lib/store/notifications';
  import { initializeTheme } from '$lib/store/theme';

  type LoginDetail = { username: string; password: string };
  async function handleLogin(event: CustomEvent<LoginDetail>) {
    await login(event.detail.username, event.detail.password);
  }

  function handleFlash(event: CustomEvent<string | null>) {
    const message = event.detail;
    if (message) {
      showTaskToast(message, `flash-${Date.now()}`);
    }
  }

  // Change-password dialog visibility. Held at the page root (rendered inside
  // .shell but outside the taskbar) so the modal escapes the taskbar's stacking
  // context and can paint above open windows.
  let showChangePassword = false;
  function openChangePassword() {
    showChangePassword = true;
  }
  function closeChangePassword() {
    showChangePassword = false;
  }

  // Themes dialog visibility (modal is rendered inside Taskbar via Portal)
  function openThemes() {
    // Themes modal is handled entirely within Taskbar component
  }

  onMount(() => {
    if (browser) {
      void checkSession();
      // Surface any upload sessions remembered from before a refresh in the
      // taskbar (paused), so they can be resumed from where they left off.
      uploadManager.loadPersisted().then(() => {
        // loadPersisted now awaits blob hydration so sessions are fully
        // initialized when this callback runs.
      });
      // Read the server's upload sizing once and configure the shared
      // UploadManager so file slicing and the global concurrency limit match
      // the server (and stay within the limits that avoid upload failures).
      fetchUploadConfig()
        .then(({ uploadChunkSize, maxConcurrentChunkUploads, previewTextExtensions, previewImageExtensions, previewVideoExtensions, theme }) => {
          uploadManager.configure({
            chunkSize: uploadChunkSize,
            maxConcurrent: maxConcurrentChunkUploads
          });
          // Initialize theme from server config
          initializeTheme(theme);
          // Set preview config for file type checking across components
          setPreviewConfig(getPreviewConfig({
            uploadChunkSize,
            maxConcurrentChunkUploads,
            previewTextExtensions,
            previewImageExtensions,
            previewVideoExtensions,
            theme,
          }));
        })
        .catch(() => {
          // A missing/unreachable config falls back to the manager defaults.
        });

      // Listen for flash messages (e.g., file save errors) and show toast notifications
      window.addEventListener('filetoaster:flash', handleFlash as EventListener);

      // Cancel all running search tasks when the page is about to unload
      // (browser refresh, tab close, navigation away). This ensures server
      // resources are freed and queued tasks can proceed.
      window.addEventListener('pagehide', () => {
        void cancelAllRunningSearches();
      });
    }
  });

  onDestroy(() => {
    if (browser) {
      window.removeEventListener('filetoaster:flash', handleFlash as EventListener);
    }
  });
</script>

<svelte:window onkeydown={(e) => (e.key === 'Escape' && e.preventDefault())} />

{#if $auth.status === 'authenticated'}
  <div class="shell">
    <Desktop />
    {#each $windows as win (win.id)}
      {#if win.type === 'preview'}
        <PreviewWindow window={win} />
      {:else if win.type === 'text-preview'}
        <TextPreviewWindow window={win} />
      {:else}
        <Window window={win} />
      {/if}
    {/each}
    <Taskbar onChangePassword={openChangePassword} onThemes={openThemes} />
    <ChangePassword open={showChangePassword} on:close={closeChangePassword} />
    <ShortcutsOverlay />
  </div>
{:else if $auth.status === 'unauthenticated'}
  <div class="login-shell">
    <Login on:submit={handleLogin} />
  </div>
{:else}
  <div class="shell">
    <div class="loading">Loading…</div>
  </div>
{/if}

<style>
  .shell {
    position: fixed;
    inset: 0;
  }
  .login-shell {
    display: grid;
    place-items: center;
    min-height: 100vh;
    padding: 20px;
  }
  .loading {
    color: var(--chrome-text-muted);
    font-size: 14px;
    letter-spacing: 0.02em;
  }
</style>
