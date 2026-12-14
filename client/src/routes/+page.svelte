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
  import { loadServerConfig } from '$lib/store/serverconfig';
  import { cancelAllRunningSearches } from '$lib/store/search';
  import { showTaskToast } from '$lib/store/notifications';

  type LoginDetail = { username: string; password: string };
  async function handleLogin(event: CustomEvent<LoginDetail>) {
    const ok = await login(event.detail.username, event.detail.password);
    if (ok) {
      // Login succeeded and the session cookie is set: load the auth-gated
      // server config (GET /api/config) now, never before.
      void loadServerConfig();
    }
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
      // Hydrate the session from the server. The upload/preview/theme config
      // (GET /api/config) is auth-gated, so it is only loaded once a session
      // exists: right away when the existing cookie is still valid, otherwise
      // after a successful login (see handleLogin). Loading it before login
      // would both fail with 401 and, by design, must not be possible.
      void checkSession().then((authenticated) => {
        if (authenticated) {
          void loadServerConfig();
        }
      });
      // Surface any upload sessions remembered from before a refresh in the
      // taskbar (paused), so they can be resumed from where they left off.
      uploadManager.loadPersisted().then(() => {
        // loadPersisted now awaits blob hydration so sessions are fully
        // initialized when this callback runs.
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
