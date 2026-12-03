<script lang="ts">
  import { isArchiveFile } from '$lib/fs/archive';
  import { isVideoFile, DEFAULT_VIDEO_EXTENSIONS } from '$lib/fs/api';

  let { type = 'doc', color = 'var(--accent)', name = '' }: { type?: string; color?: string; name?: string } = $props();

  // Check if a file is a text file by extension
  function isTextFile(filename: string): boolean {
    const ext = filename.toLowerCase().split('.').pop();
    return ['txt', 'md', 'log', 'json', 'yaml', 'yml', 'xml', 'csv', 'html', 'htm', 'css', 'js', 'ts', 'jsx', 'tsx', 'py', 'rs', 'go', 'java', 'c', 'cpp', 'h', 'hpp', 'sh', 'bash', 'zsh', 'fish', 'toml', 'ini', 'cfg', 'conf', 'properties', 'sql', 'php', 'rb', 'pl', 'lua', 'vim', 'dockerfile', 'gitignore', 'gitattributes', 'editorconfig', 'env', 'eslintrc', 'prettierrc', 'babelrc', 'stylelintrc', 'markdown', 'rst', 'tex', 'adoc', 'asciidoc'].includes(ext ?? '');
  }

  const isText = $derived(name && isTextFile(name));
  const isArchive = $derived(name && isArchiveFile(name));
  const isVideo = $derived(name && isVideoFile(name, { textExtensions: new Set(), imageExtensions: new Set(), videoExtensions: new Set(DEFAULT_VIDEO_EXTENSIONS.map(e => e.toLowerCase())) }));
  const iconType = $derived(type === 'folder' ? 'folder' : (isArchive ? 'archive' : (isText ? 'text' : (isVideo ? 'video' : type))));
</script>

<span class="fg" style="color:{color}" aria-hidden="true">
  {#if iconType === 'folder'}
    <img class="folder-logo" src="/filetoaster-directory.svg" alt="" />
  {:else if iconType === 'image'}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <rect x="3" y="4" width="14" height="13" rx="1.5" />
      <circle cx="7.5" cy="8.5" r="1.3" />
      <path d="m6 16 3.5-3.5 2 2L13 12l2 3" />
    </svg>
  {:else if iconType === 'text'}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <path d="M5 2h6l4 4v12H5a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z" />
      <path d="M8 7h6M8 11h6M8 15h4" />
    </svg>
  {:else if iconType === 'sheet'}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <path d="M5 2h6l4 4v12H5a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z" />
      <path d="M7 10h6M7 13h6M9 7v6" />
    </svg>
  {:else if iconType === 'archive'}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <rect x="2" y="4" width="16" height="12" rx="2" />
      <path d="M3 10h14" />
      <path d="M5 6h3M9 6h3M13 6h3" />
    </svg>
  {:else if iconType === 'video'}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <rect x="2" y="3" width="16" height="14" rx="3" />
      <polygon points="7,5 7,15 14,10" fill="currentColor" stroke="none" />
    </svg>
  {:else}
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" width="100%" height="100%">
      <path d="M5 2h6l4 4v12H5a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z" />
    </svg>
  {/if}
</span>

<style>
  .fg {
    display: grid;
    place-items: center;
    width: 26px;
    height: 26px;
    border-radius: 8px;
    background: var(--surface-inset);
  }
  .fg svg,
  .folder-logo {
    width: 16px;
    height: 16px;
  }
</style>
