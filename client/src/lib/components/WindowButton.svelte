<script lang="ts">
  import { displayName, focusWindow, toggleMinimize, type AppWindow } from '$lib/store/windows';

  let { window: win, active }: { window: AppWindow; active: boolean } = $props();
  let label = $derived(displayName(win));
  let isRoot = $derived(win.path === win.rootPath);
  let isPreview = $derived(win.type === 'preview');
  let isTextPreview = $derived(win.type === 'text-preview');
</script>

<button
  class="window-button"
  class:active={active}
  class:minimized={win.minimized}
  title={win.minimized ? `${label} (minimized)` : label}
  onclick={() => (win.minimized ? toggleMinimize(win.id) : focusWindow(win.id))}
>
  <span class="icon" aria-hidden="true">
    {#if isPreview}
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
        <rect x="3" y="3" width="18" height="18" rx="2" ry="2" />
        <circle cx="8.5" cy="8.5" r="1.5" />
        <path d="M21 15l-5-5L5 21" />
      </svg>
    {:else if isTextPreview}
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
        <polyline points="10 9 9 9 8 9" />
      </svg>
    {:else}
      <img src="/filetoaster-directory.svg" alt="" class="icon-img" />
    {/if}
  </span>
  <span class="indicator" aria-hidden="true"></span>
  <span class="name">{label}</span>
</button>

<style>
  .window-button {
    display: inline-flex;
    align-items: center;
    gap: 9px;
    max-width: 180px;
    height: 38px;
    padding: 0 13px;
    background: var(--chrome-btn-bg);
    border: 1px solid var(--chrome-btn-border);
    border-radius: 10px;
    color: var(--taskbar-text);
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    transition: all 150ms ease;
    box-shadow: inset 0 1px 0 var(--chrome-btn-inset);
  }
  .window-button:hover {
    background: var(--chrome-btn-bg-hover);
    border-color: var(--chrome-btn-border-hover);
    box-shadow:
      var(--chrome-btn-shadow),
      inset 0 1px 0 var(--chrome-btn-inset-hover);
  }
  .window-button:active {
    transform: scale(0.98);
  }
  .window-button:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .window-button.active {
    background: var(--taskbar-active);
    border-color: var(--chrome-active-border);
    color: var(--chrome-active-text);
    box-shadow:
      var(--chrome-active-shadow),
      inset 0 1px 0 var(--chrome-btn-inset-hover);
  }
  .window-button.minimized {
    opacity: 0.55;
    border-color: var(--chrome-min-border);
    background: var(--chrome-min-bg);
  }
  .window-button.minimized:hover {
    opacity: 0.8;
    background: var(--chrome-min-bg-hover);
    border-color: var(--chrome-min-border-hover);
  }
  .icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    flex: none;
    color: currentColor;
    opacity: 0.9;
  }
  .icon-img {
    width: 16px;
    height: 16px;
  }
  .indicator {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ok);
    flex: none;
    opacity: 0.8;
    box-shadow: 0 0 6px var(--ok);
    transition: all 150ms ease;
  }
  .window-button.active .indicator {
    background: var(--accent-2);
    box-shadow: 0 0 8px var(--accent-2);
    opacity: 1;
  }
  .window-button.minimized .indicator {
    background: var(--warn);
    box-shadow: 0 0 6px var(--warn);
  }
  .name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 130px;
  }
</style>