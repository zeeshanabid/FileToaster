<script lang="ts">
  import { onMount } from 'svelte';
  import FileIcon from './FileIcon.svelte';
  import type { ArchiveInfo } from '$lib/fs/api';
  import { formatSize, formatDate } from '$lib/fs/format';

  let { info, loading, onClose }: { info: ArchiveInfo; loading: boolean; onClose: () => void } = $props();

  let dialog: HTMLDivElement | null = $state(null);
  onMount(() => dialog?.focus());

  function onBackdrop(e: MouseEvent) {
    if (e.target === e.currentTarget) onClose();
  }
  function onKey(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
    }
  }

  function getIconType(name: string, isDir: boolean): string {
    if (isDir) return 'folder';
    const ext = name.toLowerCase().split('.').pop();
    const textExts = ['txt', 'md', 'log', 'json', 'yaml', 'yml', 'xml', 'csv', 'html', 'htm', 'css', 'js', 'ts', 'jsx', 'tsx', 'py', 'rs', 'go', 'java', 'c', 'cpp', 'h', 'hpp', 'sh', 'bash', 'zsh', 'fish', 'toml', 'ini', 'cfg', 'conf', 'properties', 'sql', 'php', 'rb', 'pl', 'lua', 'vim', 'dockerfile', 'gitignore', 'gitattributes', 'editorconfig', 'env', 'eslintrc', 'prettierrc', 'babelrc', 'stylelintrc', 'markdown', 'rst', 'tex', 'adoc', 'asciidoc'];
    const imageExts = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg', 'tif', 'tiff', 'ico', 'heic', 'avif', 'jxl'];
    if (textExts.includes(ext ?? '')) return 'text';
    if (imageExts.includes(ext ?? '')) return 'image';
    return 'doc';
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div class="overlay" role="presentation" onmousedown={onBackdrop} onkeydown={onKey} tabindex="-1">
  <div
    class="dialog"
    role="dialog"
    aria-modal="true"
    aria-label="Archive Preview"
    data-testid="archive-preview-dialog"
    bind:this={dialog}
    tabindex="0"
  >
    <header class="dlg-header">
      <span class="dlg-title">Archive Preview: {info.name}</span>
      <button class="dlg-close" type="button" aria-label="Close" onclick={() => onClose()}>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" width="100%" height="100%">
          <path d="M7 7l10 10M17 7L7 17" />
        </svg>
      </button>
    </header>

    {#if loading}
      <div class="loading">
        <div class="spinner"></div>
        <div class="loading-label">Analyzing archive…</div>
      </div>
    {:else}
      <div class="summary">
      <div class="stat">
        <span class="stat-val">{info.rootFiles + info.rootDirs}</span>
        <span class="stat-label">Root items ({info.rootFiles} files, {info.rootDirs} directories)</span>
      </div>
      <div class="stat">
        <span class="stat-val">{info.totalFiles}</span>
        <span class="stat-label">Total files</span>
      </div>
      <div class="stat">
        <span class="stat-val">{info.totalDirs}</span>
        <span class="stat-label">Total directories</span>
      </div>
      <div class="stat">
        <span class="stat-val">{formatSize(info.archiveSize)}</span>
        <span class="stat-label">Archive size</span>
      </div>
      <div class="stat">
        <span class="stat-val">{formatSize(info.estimatedSize)}</span>
        <span class="stat-label">Estimated extracted size</span>
      </div>
      <div class="stat">
        <span class="stat-val">{info.format.toUpperCase()}</span>
        <span class="stat-label">Format</span>
      </div>
      {#if info.truncated}
      <div class="stat truncated">
        <span class="stat-val">10,000+</span>
        <span class="stat-label">Totals truncated</span>
      </div>
      {/if}
    </div>

    <div class="items">
      {#if info.entries.length === 0}
        <div class="empty">This archive is empty.</div>
      {:else}
        <table class="list">
          <thead>
            <tr>
              <th>Name</th>
              <th>Type</th>
              <th>Size</th>
              <th>Modified</th>
            </tr>
          </thead>
          <tbody>
            {#each info.entries as entry (entry.name)}
              <tr class="row">
                <td class="name">
                  <span class="fg" aria-hidden="true">
                    <FileIcon type={getIconType(entry.name, entry.isDir)} name={entry.name} />
                  </span>
                  <span class="rname" title={entry.name}>{entry.name}</span>
                </td>
                <td class="type">{entry.isDir ? 'Directory' : 'File'}</td>
                <td class="size">{entry.isDir ? '-' : formatSize(entry.size)}</td>
                <td class="date">{entry.modified}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
    </div>
    {/if}

    <footer class="dlg-footer">
      <button class="dlg-ok" type="button" onclick={() => onClose()}>Close</button>
    </footer>
  </div>
</div>

<style>
  .overlay {
    position: fixed;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgba(11, 17, 32, 0.5);
    backdrop-filter: blur(2px);
    z-index: 1000;
    padding: 24px;
  }
  .dialog {
    display: flex;
    flex-direction: column;
    width: 100%;
    max-width: 800px;
    max-height: 100%;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 14px;
    box-shadow: var(--shadow-popover);
    overflow: hidden;
    outline: none;
  }
  .dlg-header {
    display: flex;
    align-items: center;
    gap: 10px;
    height: 48px;
    padding: 0 12px;
    background: var(--surface-soft);
    border-bottom: 1px solid var(--border);
    flex: none;
  }
  .dlg-title {
    font-size: 14px;
    font-weight: 600;
    color: var(--text);
  }
  .dlg-close {
    display: grid;
    place-items: center;
    margin-left: auto;
    width: 30px;
    height: 30px;
    background: transparent;
    border: none;
    border-radius: 8px;
    color: var(--text-muted);
    cursor: pointer;
  }
  .dlg-close:hover {
    background: var(--alert);
    color: #fff;
  }
  .dlg-close svg {
    width: 14px;
    height: 14px;
  }
  .summary {
    display: grid;
    grid-template-columns: repeat(6, 1fr);
    gap: 1px;
    background: var(--border);
    border-bottom: 1px solid var(--border);
    flex: none;
  }
  .stat {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 2px;
    padding: 12px 8px;
    background: var(--surface);
    text-align: center;
  }
  .stat-val {
    font-size: 16px;
    font-weight: 700;
    color: var(--accent-strong);
  }
  .stat-label {
    font-size: 10px;
    color: var(--text-muted);
    line-height: 1.2;
  }
  .items {
    flex: 1;
    min-height: 0;
    overflow: auto;
  }
  .empty {
    display: grid;
    place-items: center;
    height: 120px;
    color: var(--text-faint);
    font-size: 13px;
  }
  .list {
    border-collapse: collapse;
    width: 100%;
    font-size: 13px;
  }
  thead th {
    position: sticky;
    top: 0;
    background: var(--surface-soft);
    border-bottom: 1px solid var(--border);
    padding: 6px 10px;
    text-align: left;
    font-weight: 600;
    color: var(--text-muted);
    white-space: nowrap;
  }
  thead th:first-child {
    border-top-left-radius: 8px;
  }
  thead th:last-child {
    border-top-right-radius: 8px;
  }
  .row td {
    padding: 7px 10px;
    border-bottom: 1px solid var(--surface-inset);
    vertical-align: middle;
  }
  .row:hover td {
    background: var(--surface-soft);
  }
  .name {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
  }
  .fg {
    flex: none;
  }
  .rname {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .type {
    width: 1%;
    white-space: nowrap;
    color: var(--text-muted);
    min-width: 80px;
  }
  .size,
  .date {
    width: 1%;
    white-space: nowrap;
    text-align: right;
    color: var(--text-muted);
  }
  .date {
    min-width: 156px;
  }
  .loading {
    display: grid;
    place-items: center;
    padding: 80px 0;
    min-height: 200px;
    flex: 1;
  }
  .spinner {
    width: 40px;
    height: 40px;
    border: 4px solid var(--surface-inset);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin {
    to { transform: rotate(360deg); }
  }
  .loading-label {
    margin-top: 14px;
    font-size: 13px;
    font-weight: 500;
    color: var(--text-muted);
  }
  .dlg-footer {
    display: flex;
    justify-content: flex-end;
    padding: 10px 12px;
    border-top: 1px solid var(--border);
    background: var(--surface-soft);
    flex: none;
  }
  .dlg-ok {
    height: 32px;
    padding: 0 18px;
    font: inherit;
    font-size: 13px;
    font-weight: 600;
    color: #fff;
    background: var(--accent);
    border: 1px solid var(--accent);
    border-radius: 8px;
    cursor: pointer;
    transition: background-color 0.15s ease, border-color 0.15s ease, box-shadow 0.15s ease;
  }
  .dlg-ok:hover {
    background: var(--accent-strong);
    border-color: var(--accent-strong);
    box-shadow: 0 2px 8px rgba(var(--accent-rgb), 0.3);
  }
  .dlg-ok:active {
    transform: scale(0.98);
  }
  @media (max-width: 560px) {
    .summary {
      grid-template-columns: repeat(3, 1fr);
    }
  }
</style>