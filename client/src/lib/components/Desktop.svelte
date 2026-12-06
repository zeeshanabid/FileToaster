<script lang="ts">
  import { onMount } from 'svelte';
  import { ROOTS, fetchRoots, type Root } from '$lib/roots';
  import { openWindow } from '$lib/store/windows';
  import FolderIcon from './FolderIcon.svelte';
  import { version } from '$lib/store/version';

  let roots = $state<Root[]>([]);
  let error = $state<string | null>(null);

  onMount(async () => {
    try {
      roots = await fetchRoots();
      error = null;
    } catch {
      // Only fall back to the demo folders after the server has responded, so
      // the real roots never flash in first. Marks the state loaded regardless.
      roots = ROOTS;
      error = 'Could not load folders from the server; showing default folders.';
    }
  });
</script>

<div class="desktop">
  {#each roots as root (root.id)}
    <FolderIcon root={root} onopen={openWindow} />
  {/each}
  
  <div class="version-badge" aria-label="Version {version}">{version}</div>
</div>

{#if error}
  <div class="hint">Could not load folders from the server; showing default folders.</div>
{/if}

<style>
  .desktop {
    position: absolute;
    inset: 0;
    padding: 44px 48px 72px;
    display: flex;
    flex-wrap: wrap;
    align-content: flex-start;
    gap: 14px;
    align-items: flex-start;
  }
  .hint {
    position: absolute;
    bottom: 84px;
    left: 48px;
    font-size: 12px;
    color: var(--chrome-text-muted);
  }
  
  .version-badge {
    position: absolute;
    bottom: 76px;
    right: 28px;
    font-size: 11px;
    font-weight: 500;
    color: var(--chrome-text-faint);
    letter-spacing: 0.02em;
    user-select: none;
    transition: color 0.2s ease;
    z-index: 100;
  }
  .version-badge:hover {
    color: var(--chrome-text-strong);
  }
</style>
