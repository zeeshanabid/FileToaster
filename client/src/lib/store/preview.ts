import { writable, type Readable } from 'svelte/store';
import type { PreviewConfig } from '$lib/fs/api';

const previewConfig = writable<PreviewConfig | null>(null);

export const previewConfigStore: Readable<PreviewConfig | null> = {
  subscribe: previewConfig.subscribe,
};

export function setPreviewConfig(config: PreviewConfig) {
  previewConfig.set(config);
}

export function getPreviewConfig(): PreviewConfig | null {
  let config: PreviewConfig | null = null;
  previewConfig.subscribe(c => { config = c; })();
  return config;
}