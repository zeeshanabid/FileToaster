<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import { derived, get } from 'svelte/store';
  import {
    closeWindow,
    focusWindow,
    isActiveWindow,
    toggleMinimize,
    updateWindow,
    windows,
    type AppWindow
  } from '$lib/store/windows';
  import { previewFile, isTextFile } from '$lib/fs/api';
  import { basename, isS3Path } from '$lib/fs/paths';
  import { previewConfigStore } from '$lib/store/preview';

  interface TextPreviewWindow extends AppWindow {
    previewToken?: string;
    previewPath?: string;
    parentWindowId?: string;
  }

  let { window: winProp }: { window: TextPreviewWindow } = $props();

  // Flash function for status messages
  function flash(message: string | null) {
    // Dispatch a custom event that the main window can handle
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('filetoaster:flash', { detail: message }));
    }
  }

  const selection = derived(windows, ($all) => $all.find((w) => w.id === winProp.id) ?? null);
  let win = $state<TextPreviewWindow | null>(null);
  let stop: (() => void) | undefined;
  let content = $state<string>('');
  let loading = $state(false);
  let error = $state<string | null>(null);
  let editMode = $state(false);
  let saving = $state(false);
  let contentModified = $state(false);
  let textareaEl: HTMLTextAreaElement | null = $state(null);
  // Status bar state
  let cursorLine = $state(1);
  let cursorColumn = $state(1);

  // Preview config from server
  const previewConfig = $derived.by(() => get(previewConfigStore));

  // Editing (and saving) is a local-root feature: the server rejects saves to
  // S3 objects, so the edit affordances are hidden for S3 preview paths.
  const canEdit = $derived(!isS3Path(win?.previewPath ?? winProp.previewPath ?? ''));

  onMount(() => {
    stop = selection.subscribe((w) => {
      win = w as TextPreviewWindow | null;
    });
    document.addEventListener('keydown', onWindowKeydown);
    window.addEventListener('filetoaster:preview-update', onPreviewUpdate as EventListener);
    // Load initial content if we have a preview path
    if (winProp.previewPath) {
      loadContent(winProp.previewPath);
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

  const MIN_W = 400;
  const MIN_H = 300;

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

    // Escape closes the preview window (only in view mode)
    if (e.key === 'Escape' && !editMode) {
      e.preventDefault();
      close();
      return;
    }
    // Ctrl+S to save in edit mode
    if (e.key === 's' && (e.ctrlKey || e.metaKey) && editMode) {
      e.preventDefault();
      saveContent();
      return;
    }
    // Ctrl+E to toggle edit mode (local files only; S3 objects are read-only)
    if (e.key === 'e' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      toggleEditMode();
      return;
    }
    // ArrowUp/ArrowDown to navigate between text files in parent window
    if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && winProp.parentWindowId) {
      e.preventDefault();
      const direction = e.key === 'ArrowUp' ? -1 : 1;
      window.dispatchEvent(new CustomEvent('filetoaster:preview-navigate', {
        detail: { parentWindowId: winProp.parentWindowId, direction }
      }));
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

  function toggleEditMode() {
    if (!win || !canEdit) return;
    editMode = !editMode;
    if (editMode) {
      // Focus textarea after switching to edit mode
      setTimeout(() => textareaEl?.focus(), 0);
    }
  }

  // Load content via preview token
  async function loadContent(path: string) {
    if (!win) return;
    loading = true;
    error = null;
    contentModified = false;
    editMode = false;
    try {
      const token = await previewFile(path);
      const res = await fetch('/preview/' + token, { credentials: 'include' });
      if (!res.ok) {
        throw new Error('Failed to load file content');
      }
      content = await res.text();
      win.previewToken = token;
      win.previewPath = path;
      updateWindow(win.id, { previewToken: token, previewPath: path });
    } catch (err) {
      error = err instanceof Error ? err.message : 'could not load file';
      content = '';
    } finally {
      loading = false;
    }
  }

  // Handle preview update events from parent window
  function onPreviewUpdate(e: CustomEvent) {
    const { windowId, path } = e.detail;
    if (windowId !== win?.parentWindowId) return;
    if (win && previewConfig && isTextFile(path, previewConfig)) {
      loadContent(path);
    }
  }

  function onContentInput() {
    contentModified = true;
  }

  function updateCursorPosition() {
    if (!textareaEl) return;
    const pos = textareaEl.selectionStart;
    const textBeforeCursor = content.substring(0, pos);
    const lines = textBeforeCursor.split('\n');
    cursorLine = lines.length;
    cursorColumn = lines[lines.length - 1].length + 1;
  }

  async function saveContent() {
    if (!win || !win.previewPath) return;
    saving = true;
    try {
      // Call the server to save the file
      const res = await fetch('/api/fs/save', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: win.previewPath, content })
      });
      if (!res.ok) {
        const payload = (await res.json().catch(() => ({}))) as { error?: unknown };
        const message =
          typeof payload.error === 'string' && payload.error
            ? payload.error
            : `save failed (${res.status})`;
        throw new Error(message);
      }
      contentModified = false;
      editMode = false;
      flash('File saved successfully.');
    } catch (err) {
      flash(err instanceof Error ? err.message : 'could not save file');
    } finally {
      saving = false;
    }
  }

  // Title is the file name
  let title = $derived(win?.previewPath ? basename(win.previewPath) : 'Text Preview');
</script>

<div
  class="window text-preview-window"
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
      {#if !editMode}
        {#if canEdit}
        <button
          class="window-btn edit-btn"
          type="button"
          aria-label="Edit"
          onclick={toggleEditMode}
          title="Edit (Ctrl+E)"
        >
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
            <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
            <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
          </svg>
        </button>
        {/if}
      {:else}
        <button
          class="window-btn save-btn"
          type="button"
          aria-label="Save"
          onclick={saveContent}
          disabled={saving || !contentModified}
          title="Save (Ctrl+S)"
        >
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
            <path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z" />
            <polyline points="17 21 17 13 7 13 7 21" />
            <polyline points="7 3 7 8 15 8" />
          </svg>
        </button>
        <button
          class="window-btn cancel-btn"
          type="button"
          aria-label="Cancel"
          onclick={toggleEditMode}
          title="Cancel"
        >
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true">
            <path d="M3 7v6h6" />
            <path d="M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13" />
          </svg>
        </button>
      {/if}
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
    {#if error}
      <div class="preview-error">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" width="48" height="48" aria-hidden="true">
          <path d="M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z" />
          <path d="M12 16v-4M12 8h.01" />
        </svg>
        <p>{error}</p>
      </div>
    {:else if loading}
      <div class="preview-loading">
        <div class="spinner" aria-hidden="true"></div>
        <p>Loading file…</p>
      </div>
    {:else if editMode}
      <div class="editor-container">
        <textarea
          bind:this={textareaEl}
          bind:value={content}
          class="text-editor"
          oninput={onContentInput}
          onkeyup={updateCursorPosition}
          onmouseup={updateCursorPosition}
          onclick={updateCursorPosition}
          spellcheck="false"
          placeholder="File content will appear here…"
        ></textarea>
        <div class="status-bar">
          <span class="status-item">Ln {cursorLine}</span>
          <span class="status-item">Col {cursorColumn}</span>
          <span class="status-item" style="flex: 1;"></span>
          <span class="status-item">{content.length} chars</span>
        </div>
      </div>
    {:else}
      <pre class="text-preview"><code>{content}</code></pre>
    {/if}
  </div>

  <div class="resize-handle" onpointerdown={onResizePointerDown} aria-label="Resize window horizontally and vertically" role="slider" tabindex="0" aria-orientation="horizontal" aria-valuemin={MIN_W} aria-valuemax={9999} aria-valuenow={size.width}></div>
</div>

<style>
  .text-preview-window {
    position: absolute;
    display: flex;
    flex-direction: column;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 14px;
    box-shadow: var(--shadow-window);
    overflow: hidden;
    min-width: 400px;
    min-height: 300px;
  }

  .text-preview-window.minimized {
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

  .window-btn:hover:not(:disabled) {
    background: var(--surface-inset);
    color: var(--text);
  }

  .window-btn:disabled {
    opacity: 0.4;
    cursor: not-allowed;
  }

  .window-btn.close:hover {
    background: var(--alert-transparent);
    color: var(--alert);
  }

  .window-btn.save-btn:hover:not(:disabled) {
    background: var(--ok-transparent);
    color: var(--ok);
  }

  .window-btn.cancel-btn:hover:not(:disabled) {
    background: var(--warn-transparent);
    color: var(--warn);
  }

  .window-btn.edit-btn:hover:not(:disabled) {
    background: var(--accent-transparent);
    color: var(--accent);
  }

  .window-btn:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  .window-content {
    flex: 1;
    display: flex;
    flex-direction: column;
    overflow: hidden;
    background: var(--surface);
    position: relative;
  }

  .text-preview {
    flex: 1;
    margin: 0;
    padding: 16px;
    overflow: auto;
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace;
    font-size: 13px;
    line-height: 1.6;
    color: var(--text);
    white-space: pre-wrap;
    word-wrap: break-word;
  }

  .text-preview code {
    background: none;
    padding: 0;
    font-size: inherit;
  }

  .text-editor {
    flex: 1;
    margin: 0;
    padding: 16px;
    border: none;
    outline: none;
    resize: none;
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace;
    font-size: 13px;
    line-height: 1.6;
    color: var(--text);
    background: var(--surface);
    width: 100%;
    min-height: 0;
    box-sizing: border-box;
  }

  .text-editor:focus {
    outline: none;
  }

  .editor-container {
    flex: 1;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .status-bar {
    display: flex;
    align-items: center;
    gap: 16px;
    height: 28px;
    padding: 0 12px;
    background: var(--surface-soft);
    border-top: 1px solid var(--border);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace;
    font-size: 11px;
    color: var(--text-muted);
    user-select: none;
  }

  .status-item {
    display: inline-flex;
    align-items: center;
    white-space: nowrap;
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
    flex: 1;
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