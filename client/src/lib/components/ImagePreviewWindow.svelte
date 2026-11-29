<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import { derived } from 'svelte/store';
  import {
    closeWindow,
    displayName,
    focusWindow,
    isActiveWindow,
    toggleMinimize,
    updateWindow,
    windows,
    type AppWindow
  } from '$lib/store/windows';
  import { previewFile } from '$lib/fs/api';
  import { basename } from '$lib/fs/paths';

  interface PreviewWindow extends AppWindow {
    previewToken?: string;
    previewPath?: string;
    parentWindowId?: string;
  }

  let { window: winProp }: { window: PreviewWindow } = $props();

  const selection = derived(windows, ($all) => $all.find((w) => w.id === winProp.id) ?? null);
  let win = $state<PreviewWindow | null>(null);
  let stop: (() => void) | undefined;
  let imageUrl = $state<string>('');
  let imageLoaded = $state(false);
  let imageError = $state<string | null>(null);
  let naturalWidth = $state(0);
  let naturalHeight = $state(0);

  onMount(() => {
    stop = selection.subscribe((w) => {
      win = w as PreviewWindow | null;
    });
    document.addEventListener('keydown', onWindowKeydown);
    window.addEventListener('filetoaster:preview-update', onPreviewUpdate as EventListener);
    // Load initial image if we have a preview path
    if (winProp.previewPath) {
      loadImage(winProp.previewPath);
    }
  });

  onDestroy(() => {
    stop?.();
    document.removeEventListener('keydown', onWindowKeydown);
    window.removeEventListener('filetoaster:preview-update', onPreviewUpdate as EventListener);
  });

  // --- geometry: drag (header) and resize (bottom-right handle) ---
  let rootEl: HTMLElement | null = $state(null);
  let pos = $state<{ x: number; y: number } | null>(null);
  let dragging = $state(false);
  let resizeStart = $state({ x: 0, y: 0, w: 0, h: 0 });
  let resizing = $state(false);
  let size = $state({ width: 0, height: 0 });

  // Initialize size from props and sync when props change
  $effect(() => {
    size.width = winProp.width;
    size.height = winProp.height;
    if (pos === null) {
      pos = { x: winProp.x, y: winProp.y };
    }
  });

  const MIN_W = 320;
  const MIN_H = 240;

  function addMoveListeners() {
    window.addEventListener('pointermove', onPointerMove);
    window.addEventListener('pointerup', onPointerUp);
  }
  function removeMoveListeners() {
    window.removeEventListener('pointermove', onPointerMove);
    window.removeEventListener('pointerup', onPointerUp);
  }
  function onHeaderPointerDown(e: PointerEvent) {
    if (pos === null) pos = { x: winProp.x, y: winProp.y };
    dragStart = { x: e.clientX, y: e.clientY };
    dragOrigin = pos ? { ...pos } : { x: winProp.x, y: winProp.y };
    dragging = true;
    addMoveListeners();
  }
  let dragStart = $state({ x: 0, y: 0 });
  let dragOrigin = $state<{ x: number; y: number } | null>(null);
  function onResizePointerDown(e: PointerEvent) {
    e.stopPropagation();
    resizeStart = { x: e.clientX, y: e.clientY, w: size.width, h: size.height };
    resizing = true;
    addMoveListeners();
  }
  function onPointerMove(e: PointerEvent) {
    if (resizing) {
      size.width = Math.max(MIN_W, resizeStart.w + (e.clientX - resizeStart.x));
      size.height = Math.max(MIN_H, resizeStart.h + (e.clientY - resizeStart.y));
    } else if (dragOrigin) {
      pos = {
        x: Math.max(0, dragOrigin.x + (e.clientX - dragStart.x)),
        y: Math.max(0, dragOrigin.y + (e.clientY - dragStart.y))
      };
    }
  }
  function onPointerUp() {
    dragging = false;
    resizing = false;
    removeMoveListeners();
    // Persist window geometry
    if (win) {
      updateWindow(win.id, { x: pos?.x ?? winProp.x, y: pos?.y ?? winProp.y, width: size.width, height: size.height });
    }
  }

  // Keyboard handling for preview window
  function onWindowKeydown(e: KeyboardEvent) {
    if (!win || win.minimized) return;
    const targetNode = e.target as Node | null;
    const insideThisWindow = !!targetNode && !!rootEl && rootEl.contains(targetNode);
    const targetEl = e.target as HTMLElement | null;
    const insideOtherWindow =
      !insideThisWindow &&
      !!targetEl &&
      typeof targetEl.closest === 'function' &&
      !!targetEl.closest('.window');
    if (insideOtherWindow) return;
    if (!insideThisWindow && !isActiveWindow(winProp.id)) return;
    if (isTextInputTarget(e.target)) return;

    // Escape closes the preview window
    if (e.key === 'Escape') {
      e.preventDefault();
      close();
      return;
    }
  }

  function isTextInputTarget(target: EventTarget | null): boolean {
    const el = target as HTMLElement | null;
    if (!el || typeof el.tagName !== 'string') return false;
    const tag = el.tagName;
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable === true;
  }

  function close() {
    if (win) {
      closeWindow(win.id);
    }
  }

  function handleToggleMinimize() {
    if (win) {
      toggleMinimize(win.id);
    }
  }

  // Load image via preview token
  async function loadImage(path: string) {
    if (!win) return;
    imageError = null;
    imageLoaded = false;
    try {
      const token = await previewFile(path);
      imageUrl = '/preview/' + token;
      win.previewToken = token;
      win.previewPath = path;
      updateWindow(win.id, { previewToken: token, previewPath: path });
    } catch (err) {
      imageError = err instanceof Error ? err.message : 'could not load image';
    }
  }

  function onImageLoad(e: Event) {
    const img = e.target as HTMLImageElement;
    naturalWidth = img.naturalWidth;
    naturalHeight = img.naturalHeight;
    imageLoaded = true;
  }

  function onImageError() {
    imageError = 'Failed to load image';
    imageLoaded = false;
  }

  // Handle preview update events from parent window
  function onPreviewUpdate(e: CustomEvent) {
    const { windowId, path } = e.detail;
    if (windowId !== win?.parentWindowId) return;
    if (win) {
      loadImage(path);
    }
  }

  // Title is the image name
  let title = $derived(win?.previewPath ? basename(win.previewPath) : 'Image Preview');
</script>

<div
  class="window preview-window"
  class:minimized={win?.minimized}
  bind:this={rootEl}
  style="left: {pos?.x ?? winProp.x}px; top: {pos?.y ?? winProp.y}px; width: {size.width}px; height: {size.height}px; z-index: {winProp.zIndex};"
  role="dialog"
  aria-modal="false"
  aria-label={title}
  tabindex="0"
  onmousedown={() => focusWindow(winProp.id)}
>
  <header class="window-header" onpointerdown={onHeaderPointerDown} aria-roledescription="draggable" role="application">
    <div class="window-title">{title}</div>
    <div class="window-controls">
      <button
        class="window-btn"
        type="button"
        aria-label="Minimize"
        onclick={handleToggleMinimize}
        title="Minimize (Esc to close)"
      >
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
          <path d="M5 12h14" />
        </svg>
      </button>
      <button
        class="window-btn close"
        type="button"
        aria-label="Close"
        onclick={close}
        title="Close (Esc)"
      >
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
          <path d="M7 7l10 10M17 7L7 17" />
        </svg>
      </button>
    </div>
  </header>

  <div class="window-content">
    {#if imageError}
      <div class="preview-error">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" width="48" height="48" aria-hidden="true">
          <path d="M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z" />
          <path d="M12 16v-4M12 8h.01" />
        </svg>
        <p>{imageError}</p>
      </div>
    {:else if imageUrl}
      <div class="preview-image-container">
        <img
          class="preview-image"
          src={imageUrl}
          alt={title}
          onload={onImageLoad}
          onerror={onImageError}
        />
        {#if !imageLoaded}
          <div class="preview-loading-overlay">
            <div class="spinner" aria-hidden="true"></div>
            <p>Loading image…</p>
          </div>
        {/if}
      </div>
    {:else}
      <div class="preview-loading">
        <div class="spinner" aria-hidden="true"></div>
        <p>Loading image…</p>
      </div>
    {/if}
  </div>

  <div class="resize-handle" onpointerdown={onResizePointerDown} aria-label="Resize window horizontally and vertically" role="slider" tabindex="0" aria-orientation="horizontal" aria-valuemin={MIN_W} aria-valuemax={9999} aria-valuenow={size.width}></div>
</div>

<style>
  .preview-window {
    position: absolute;
    display: flex;
    flex-direction: column;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 14px;
    box-shadow: var(--shadow-window);
    overflow: hidden;
    min-width: 320px;
    min-height: 240px;
  }

  .preview-window.minimized {
    display: none;
  }

  .window-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    height: 48px;
    padding: 0 10px 0 12px;
    background: var(--surface-soft);
    border-bottom: 1px solid var(--border);
    border-radius: 14px 14px 0 0;
    user-select: none;
    cursor: grab;
  }

  .window-title {
    font-size: 13px;
    font-weight: 500;
    color: var(--text);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    flex: 1;
  }

  .window-controls {
    display: flex;
    gap: 4px;
  }

  .window-btn {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    background: transparent;
    border: none;
    border-radius: 6px;
    color: var(--text-muted);
    cursor: pointer;
    transition: background 100ms ease, color 100ms ease;
  }

  .window-btn:hover {
    background: var(--surface-inset);
    color: var(--text);
  }

  .window-btn.close:hover {
    background: var(--alert-transparent);
    color: var(--alert);
  }

  .window-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  .window-content {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    overflow: hidden;
    background: var(--surface);
    position: relative;
  }

  .preview-image-container {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 100%;
    height: 100%;
    overflow: hidden;
  }

  .preview-image {
    max-width: 100%;
    max-height: 100%;
    width: auto;
    height: auto;
    object-fit: contain;
  }

  .preview-image-container {
    position: relative;
  }

  .preview-loading-overlay {
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    color: var(--text-muted);
    background: var(--surface);
    z-index: 1;
  }

  .preview-loading,
  .preview-error {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    color: var(--text-muted);
    text-align: center;
    padding: 24px;
  }

  .preview-error svg {
    color: var(--alert);
  }

  .spinner {
    width: 32px;
    height: 32px;
    border: 3px solid var(--border);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: spin 1s linear infinite;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .resize-handle {
    position: absolute;
    right: 0;
    bottom: 0;
    width: 16px;
    height: 16px;
    cursor: se-resize;
    background: linear-gradient(135deg, transparent 50%, var(--border) 50%);
    border-radius: 0 0 12px 0;
    opacity: 0.5;
    transition: opacity 150ms ease;
  }

  .resize-handle:hover {
    opacity: 1;
  }

  .resize-handle:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -2px;
    border-radius: 0 0 12px 0;
  }
</style>