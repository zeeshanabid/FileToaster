<script lang="ts">
import { onDestroy, onMount } from 'svelte';
import { isArchiveFile } from '$lib/fs/archive';

type MenuKind = 'empty' | 'file' | 'folder' | 'multi';

interface MenuItem {
  type: 'item';
  id: string;
  label: string;
  action: string;
  svg: string;
  enabled: boolean;
  submenu?: MenuItem[];
}

interface MenuSeparator {
  type: 'sep';
}

// Check if a file is an image by extension
  function isImageFile(name: string): boolean {
    const ext = name.toLowerCase().split('.').pop();
    return ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg', 'tif', 'tiff', 'ico', 'heic', 'avif', 'jxl'].includes(ext ?? '');
  }

  // Check if a file is a text file by extension
  function isTextFile(name: string): boolean {
    const ext = name.toLowerCase().split('.').pop();
    return ['txt', 'md', 'log', 'json', 'yaml', 'yml', 'xml', 'csv', 'html', 'htm', 'css', 'js', 'ts', 'jsx', 'tsx', 'py', 'rs', 'go', 'java', 'c', 'cpp', 'h', 'hpp', 'sh', 'bash', 'zsh', 'fish', 'toml', 'ini', 'cfg', 'conf', 'properties', 'sql', 'php', 'rb', 'pl', 'lua', 'vim', 'dockerfile', 'gitignore', 'gitattributes', 'editorconfig', 'env', 'eslintrc', 'prettierrc', 'babelrc', 'stylelintrc', 'markdown', 'rst', 'tex', 'adoc', 'asciidoc'].includes(ext ?? '');
  }

  let {
    open = false,
    x = 0,
    y = 0,
    kind,
    selection = [] as Array<{ path: string; name: string; type: 'file' | 'dir' }>,
    contextPath = '/',
    canPaste = false,
    canSelectAll = false,
    canGoUp = false,
    searchActive = false,
    onClose,
    onAction
  }: {
    open?: boolean;
    x?: number;
    y?: number;
    kind: MenuKind;
    selection?: Array<{ path: string; name: string; type: 'file' | 'dir' }>;
    contextPath?: string;
    canPaste?: boolean;
    canSelectAll?: boolean;
    canGoUp?: boolean;
    searchActive?: boolean;
    onClose: () => void;
    onAction: (action: string) => void;
  } = $props();

  // Submenu state
  let openSubmenuId: string | null = $state(null);
  let submenuX = $state(0);
  let submenuY = $state(0);

  // Clamp the menu into the viewport once it is rendered.
  let clampedX = $state(0);
  let clampedY = $state(0);

  $effect(() => {
    if (!open) return;
    const menu = document.querySelector('.context-menu');
    const rect = menu?.getBoundingClientRect();
    const pad = 8;
    let nx = x;
    let ny = y;
    if (rect) {
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      if (x + rect.width > vw - pad) nx = Math.max(pad, vw - rect.width - pad);
      if (nx < pad) nx = pad;
      if (y + rect.height > vh - pad) ny = Math.max(pad, vh - rect.height - pad);
      if (ny < pad) ny = pad;
    }
    clampedX = nx;
    clampedY = ny;
  });

  // Clamp the submenu into the viewport once it is rendered.
  let clampedSubmenuX = $state(0);
  let clampedSubmenuY = $state(0);

  $effect(() => {
    if (!openSubmenuId) return;
    const menu = document.querySelector('.context-menu.submenu');
    const rect = menu?.getBoundingClientRect();
    const pad = 8;
    let nx = submenuX;
    let ny = submenuY;
    if (rect) {
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      if (nx + rect.width > vw - pad) nx = Math.max(pad, vw - rect.width - pad);
      if (nx < pad) nx = pad;
      if (ny + rect.height > vh - pad) ny = Math.max(pad, vh - rect.height - pad);
      if (ny < pad) ny = pad;
    }
    clampedSubmenuX = nx;
    clampedSubmenuY = ny;
  });

  function dismiss(e: MouseEvent) {
    // Clicking anywhere outside the menu dismisses it.
    if (!(e.target as HTMLElement).closest('.context-menu')) {
      onClose();
    }
  }
  function onKey(e: KeyboardEvent) {
    if (e.key === 'Escape') onClose();
  }

  onMount(() => {
    document.addEventListener('mousedown', dismiss, true);
    document.addEventListener('keydown', onKey);
  });
  onDestroy(() => {
    document.removeEventListener('mousedown', dismiss, true);
    document.removeEventListener('keydown', onKey);
  });

  const single = $derived(selection.length === 1 ? selection[0] : null);
  const canCutCopy = $derived(selection.length > 0);
  const canDelete = $derived(selection.length > 0);
  const canRename = $derived(selection.length === 1);
  const canCompress = $derived(selection.length > 0);
  const canDownload = $derived(single !== null && single.type === 'file');
  const canDecompress = $derived(canDownload && single !== null && isArchiveFile(single.name));
  const canInfo = $derived(selection.length > 0);
  const canNewFolder = $derived(kind === 'empty' || kind === 'folder');
  const canUpload = $derived(kind === 'empty' || kind === 'folder');
  const canPasteHere = $derived(canPaste && (kind === 'empty' || kind === 'folder'));
  const canOpen = $derived(kind === 'folder' && selection.length === 1 && selection[0]?.type === 'dir');
  const canOpenInNewWindow = $derived(kind === 'folder' && selection.length === 1 && selection[0]?.type === 'dir');
  const canOpenImage = $derived(single !== null && single.type === 'file' && isImageFile(single.name));
  const canGoUpHere = $derived(kind === 'empty' && canGoUp);
  const canTruncate = $derived(selection.length > 0 && selection.every((s) => s.type === 'file'));
  // "Open containing directory" is only meaningful for a search result, where
  // the shown item lives in a folder other than the one the window has open.
  const canOpenContainingDir = $derived(kind !== 'empty' && searchActive && selection.length > 0);
  // Preview is enabled for a single selected image file
  const canPreview = $derived(single !== null && single.type === 'file' && isImageFile(single.name));
  // Preview is enabled for a single selected text file
  const canPreviewText = $derived(single !== null && single.type === 'file' && isTextFile(single.name));
  // Preview archive is enabled for a single selected archive file (zip/tar/tar.gz)
  const canPreviewArchive = $derived(canDownload && single !== null && isArchiveFile(single.name));

  // Reload only for empty context menu
  const canReload = $derived(kind === 'empty');

  // Upload submenu items
  const uploadSubmenuItems: MenuItem[] = [
    { type: 'item', id: 'upload-files', label: 'Upload files…', action: 'upload-files', svg: '', enabled: true },
    { type: 'item', id: 'upload-folder', label: 'Upload directory…', action: 'upload-folder', svg: '', enabled: true }
  ];

  // Icon markup (24x24 viewBox, stroke currentColor) reused from the toolbar so
  // the menu looks consistent with the rest of the UI. Declared before `items`
  // because the derived block references them.
  const CUT =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><circle cx="6" cy="6" r="2.75" /><circle cx="6" cy="18" r="2.75" /><line x1="8.5" y1="8.5" x2="19" y2="19" /><line x1="8.5" y1="15.5" x2="19" y2="5" /></svg>';
  const COPY =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M9 9h10v10H9Z" /><path d="M5 15V5a2 2 0 0 1 2-2h10" /></svg>';
  const PASTE =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M8 5h8v3H8Z" /><path d="M5 8h14v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2Z" /></svg>';
  const DELETE =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M5 7h14" /><path d="M8 7V5a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2" /><path d="M6 7l1 12h10l1-12" /></svg>';
  const RENAME =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M3 17.25V21h3.75L17.89 9.64a1 1 0 0 0 0-1.41L15.77 6.11a1 1 0 0 0-1.41 0L3 15.82Z" /><path d="M17.5 4.5l2.5 2.5L19 9l-2.5-2.5Z" /></svg>';
  const COMPRESS =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M4 7a2 2 0 0 1 2-2h8l2 2h4a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1Z" /><path d="M12 10v4m0 0-2-2m2 2 2-2" /><path d="M9 18h6" /></svg>';
  const DECOMPRESS =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M4 7a2 2 0 0 1 2-2h8l2 2h4a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1Z" /><path d="M12 14v-4m0 0-2 2m2-2 2 2" /><path d="M9 18h6" /></svg>';
  const DOWNLOAD =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M12 3v11" /><path d="M7 12l5 5 5-5" /><path d="M5 20v1h14v-1" /></svg>';
  const INFO =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z" /><path d="M12 16v-4M12 8h.01" /></svg>';
  const NEW_FOLDER =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M4 6a2 2 0 0 1 2-2h4l2 2h6a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6Z" /><path d="M12 11v6M9 14h6" /></svg>';
  const UPLOAD =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M12 19V5" /><path d="M6 9l6-6 6 6" /><path d="M4 15v4h16v-4" /></svg>';
  const RELOAD =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M21 12a9 9 0 1 1-3.2-6.9" /><path d="M21 4v5h-5" /></svg>';
  const OPEN =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M3 7v10a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2H7l-2-2H3a2 2 0 0 0-2 2z" /><path d="M17 4v4h4" /></svg>';
  const OPEN_NEW_WINDOW =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M3 7v10a2 2 0 0 0 2 2h14a2 2 0 0 0-2-2V9a2 2 0 0 0-2-2H7l-2-2H3a2 2 0 0 0-2 2z" /><path d="M17 4v4h4" /><path d="M21 3v5h-5" /><path d="M14 14l7-7" /></svg>';
  const UP =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7" /></svg>';
  const SELECT_ALL =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M3 3h18v18H3z" /><path d="M7 7l3 3 7-7" /></svg>';
  const TRUNCATE =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M21 12H3" /><path d="M18 6v12" /><path d="M6 6v12" /></svg>';
  const PREVIEW =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2" ry="2" /><circle cx="8.5" cy="8.5" r="1.5" /><path d="M21 15l-5-5L5 21" /></svg>';
  const PREVIEW_TEXT =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" /><polyline points="14 2 14 8 20 8" /><line x1="16" y1="13" x2="8" y2="13" /><line x1="16" y1="17" x2="8" y2="17" /><polyline points="10 9 9 9 8 9" /></svg>';
  const PREVIEW_ARCHIVE =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><rect x="3" y="4" width="18" height="5" rx="1" /><path d="M5 9v11a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9" /><line x1="12" y1="13" x2="12" y2="17" /><line x1="9.5" y1="15.5" x2="14.5" y2="15.5" /></svg>';
  const SUBMENU_ARROW =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" width="16" height="16" aria-hidden="true"><path d="M9 18l6-6-6-6" /></svg>';

  const allItems = $derived<Array<MenuItem | MenuSeparator>>([
    { type: 'item', id: 'preview-archive', label: 'Preview', action: 'preview-archive', svg: PREVIEW_ARCHIVE, enabled: canPreviewArchive },
    { type: 'item', id: 'open-containing-directory', label: 'Open containing directory', action: 'open-containing-directory', svg: OPEN, enabled: canOpenContainingDir },
    { type: 'item', id: 'open-image', label: 'Open', action: 'open-image', svg: OPEN, enabled: canOpenImage },
    { type: 'item', id: 'open-text', label: 'Open', action: 'open-text', svg: OPEN, enabled: canPreviewText },
    { type: 'sep' },
    { type: 'item', id: 'open', label: 'Open', action: 'open', svg: OPEN, enabled: canOpen },
    { type: 'item', id: 'open-new-window', label: 'Open in new window', action: 'open-new-window', svg: OPEN_NEW_WINDOW, enabled: canOpenInNewWindow },
    { type: 'item', id: 'cut', label: 'Cut', action: 'cut', svg: CUT, enabled: canCutCopy },
    { type: 'item', id: 'copy', label: 'Copy', action: 'copy', svg: COPY, enabled: canCutCopy },
    { type: 'item', id: 'paste', label: 'Paste', action: 'paste', svg: PASTE, enabled: canPasteHere },
    { type: 'sep' },
    { type: 'item', id: 'selectall', label: 'Select all', action: 'selectall', svg: SELECT_ALL, enabled: canSelectAll },
    { type: 'sep' },
    { type: 'item', id: 'delete', label: 'Delete', action: 'delete', svg: DELETE, enabled: canDelete },
    { type: 'sep' },
    { type: 'item', id: 'rename', label: 'Rename', action: 'rename', svg: RENAME, enabled: canRename },
    { type: 'sep' },
    { type: 'item', id: 'truncate', label: 'Truncate', action: 'truncate', svg: TRUNCATE, enabled: canTruncate },
    { type: 'sep' },
    { type: 'item', id: 'compress', label: 'Compress', action: 'compress', svg: COMPRESS, enabled: canCompress },
    { type: 'item', id: 'download', label: 'Download', action: 'download', svg: DOWNLOAD, enabled: canDownload },
    { type: 'item', id: 'preview', label: 'Preview', action: 'preview', svg: PREVIEW, enabled: canPreview },
    { type: 'item', id: 'preview-text', label: 'Preview', action: 'preview-text', svg: PREVIEW_TEXT, enabled: canPreviewText },
    { type: 'item', id: 'decompress',
      label: 'Extract',
      action: 'decompress',
      svg: DECOMPRESS,
      enabled: canDecompress
    },
    { type: 'sep' },
    { type: 'item', id: 'info', label: 'Information', action: 'info', svg: INFO, enabled: canInfo },
    { type: 'sep' },
    {
      type: 'item',
      id: 'newfolder',
      label: 'New directory',
      action: 'newfolder',
      svg: NEW_FOLDER,
      enabled: canNewFolder
    },
    { type: 'item', id: 'upload', label: 'Upload', action: 'upload', svg: UPLOAD, enabled: canUpload, submenu: uploadSubmenuItems },
    { type: 'item', id: 'up', label: 'Up one directory', action: 'up', svg: UP, enabled: canGoUpHere },
    { type: 'sep' },
    { type: 'item', id: 'reload', label: 'Reload', action: 'reload', svg: RELOAD, enabled: canReload }
  ]);

  const items = $derived.by<Array<MenuItem | MenuSeparator>>(() => {
    const enabledItems = allItems.filter((item): item is MenuItem => {
      if (item.type === 'sep') return false;
      return item.enabled;
    });

    const withSeps: Array<MenuItem | MenuSeparator> = [];
    for (const item of enabledItems) {
      const prev = withSeps[withSeps.length - 1];
      if (prev && prev.type === 'sep') {
      } else if (withSeps.length > 0) {
        withSeps.push({ type: 'sep' });
      }
      withSeps.push(item);
    }
    return withSeps;
  });

  function run(action: string) {
    const item = items.find((i): i is MenuItem => i.type !== 'sep' && i.id === action);
    if (!item) return;
    onClose();
    onAction(action);
  }

  function openSubmenu(item: MenuItem, element: HTMLElement) {
    if (item.submenu && item.submenu.length > 0) {
      openSubmenuId = item.id;
      // Position submenu to the right of the parent item
      const rect = element.getBoundingClientRect();
      let nx = rect.right;
      let ny = rect.top;
      // Clamp to viewport
      const pad = 8;
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      // We'll estimate the submenu width/height, or clamp after render
      // For now just clamp Y
      if (ny < pad) ny = pad;
      submenuX = nx;
      submenuY = ny;
    }
  }

  function closeSubmenu() {
    openSubmenuId = null;
  }

  function runSubmenuAction(action: string) {
    closeSubmenu();
    onClose();
    onAction(action);
  }

  // Close submenu when main menu closes
  $effect(() => {
    if (!open) {
      closeSubmenu();
    }
  });

  // Handle mouse leave from main menu to close submenu
  function onMenuMouseLeave(e: MouseEvent) {
    // Don't close submenu if moving to it
    const submenu = document.querySelector('.context-menu.submenu');
    if (submenu && e.relatedTarget && submenu.contains(e.relatedTarget as Node)) {
      return;
    }
    closeSubmenu();
  }

  // Handle mouse leave from submenu
  function onSubmenuMouseLeave(e: MouseEvent) {
    // Don't close if moving back to main menu
    const mainMenu = document.querySelector('.context-menu:not(.submenu)');
    if (mainMenu && e.relatedTarget && mainMenu.contains(e.relatedTarget as Node)) {
      return;
    }
    closeSubmenu();
  }
</script>

{#if open}
  <div
    class="context-menu"
    role="menu"
    aria-label="Context menu"
    data-testid="context-menu"
    style="left:{clampedX}px; top:{clampedY}px"
    onmouseleave={onMenuMouseLeave}
    tabindex="0"
  >
    {#each items as item}
      {#if item.type === 'sep'}
        <div class="sep" role="separator" aria-orientation="horizontal"></div>
      {:else}
        {@const it = item as MenuItem}
        <button
          class="item"
          class:disabled={!it.enabled}
          disabled={!it.enabled}
          type="button"
          role="menuitem"
          aria-disabled={!it.enabled}
          aria-haspopup={it.submenu && it.submenu.length > 0 ? 'true' : 'false'}
          data-action={it.id}
          data-testid={"context-menu-" + it.id}
          onmouseenter={(e) => it.submenu && it.submenu.length > 0 && openSubmenu(it, e.currentTarget as HTMLElement)}
          onclick={() => run(it.action)}
        >
          <span class="icon" aria-hidden="true">{@html it.svg}</span>
          <span class="label">{it.label}</span>
          {#if it.submenu && it.submenu.length > 0}
            <span class="submenu-arrow" aria-hidden="true">{@html SUBMENU_ARROW}</span>
          {/if}
        </button>
      {/if}
    {/each}
  </div>

  {#if openSubmenuId}
    {#each items as item}
      {@const it = item as MenuItem}
      {#if it.id === openSubmenuId && it.submenu && it.submenu.length > 0}
        <div
          class="context-menu submenu"
          role="menu"
          aria-label={it.label}
          style="left:{clampedSubmenuX}px; top:{clampedSubmenuY}px"
          onmouseleave={onSubmenuMouseLeave}
          tabindex="0"
        >
          {#each it.submenu as subItem}
            <button
              class="item"
              type="button"
              role="menuitem"
              data-action={subItem.id}
              data-testid={"context-menu-" + subItem.id}
              onclick={() => runSubmenuAction(subItem.action)}
            >
              <span class="label">{subItem.label}</span>
            </button>
          {/each}
        </div>
      {/if}
    {/each}
  {/if}
{/if}

<style>
  .context-menu {
    position: fixed;
    z-index: 50;
    min-width: 172px;
    padding: 4px 0;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 8px;
    box-shadow: var(--shadow-window);
    outline: none;
  }
  .item {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 7px 12px;
    background: transparent;
    border: none;
    color: var(--text);
    font: inherit;
    font-size: 13px;
    text-align: left;
    cursor: pointer;
  }
  .item:not(:disabled):hover {
    background: var(--accent);
    color: white;
  }
  .item:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .sep {
    height: 1px;
    background: var(--border);
    margin: 4px 0;
  }
  .submenu-arrow {
    margin-left: auto;
    color: var(--text);
    opacity: 0.7;
  }
  .submenu {
    z-index: 51;
    min-width: 160px;
  }
</style>
