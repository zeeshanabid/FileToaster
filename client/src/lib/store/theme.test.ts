import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { get } from 'svelte/store';
import {
  themes,
  selectedTheme,
  currentTheme,
  getTheme,
  resolveTheme,
  setTheme,
  initializeTheme,
  DEFAULT_THEME
} from './theme';

describe('theme store', () => {
  beforeEach(() => {
    // Start each test from a clean, known state.
    document.documentElement.removeAttribute('data-theme');
    initializeTheme(DEFAULT_THEME);
  });

  afterEach(() => {
    document.documentElement.removeAttribute('data-theme');
  });

  it('lists Orange first, then Maroon, Mint, and Indigo last', () => {
    expect(themes.map((t) => t.name)).toEqual(['orange', 'maroon', 'mint', 'indigo']);
  });

  it('defaults to indigo', () => {
    expect(DEFAULT_THEME).toBe('indigo');
  });

  it('setTheme updates the store and the data-theme attribute', () => {
    setTheme('mint');
    expect(get(selectedTheme)).toBe('mint');
    expect(document.documentElement.getAttribute('data-theme')).toBe('mint');
  });

  it('initializeTheme applies a known theme from config', () => {
    initializeTheme('mint');
    expect(get(selectedTheme)).toBe('mint');
    expect(document.documentElement.getAttribute('data-theme')).toBe('mint');
  });

  it('initializeTheme falls back to the default for unknown themes', () => {
    initializeTheme('not-a-theme');
    expect(get(selectedTheme)).toBe(DEFAULT_THEME);
    expect(document.documentElement.getAttribute('data-theme')).toBe(DEFAULT_THEME);
  });

  it('resolveTheme falls back to the default for unknown themes', () => {
    expect(resolveTheme('nope').name).toBe(DEFAULT_THEME);
  });

  it('getTheme returns the matching theme', () => {
    expect(getTheme('orange').displayName).toBe('Orange');
    expect(getTheme('maroon').displayName).toBe('Maroon');
    expect(getTheme('mint').displayName).toBe('Mint');
    expect(getTheme('indigo').displayName).toBe('Indigo');
  });

  it('currentTheme derives from selectedTheme', () => {
    setTheme('mint');
    expect(get(currentTheme).name).toBe('mint');
  });

  it('reads the initial theme from the server-injected data-theme attribute', async () => {
    // Simulate the server baking data-theme="mint" into <html> from the config
    // file, then (re)load the module so initialThemeName() reads it back.
    document.documentElement.setAttribute('data-theme', 'mint');
    vi.resetModules();
    const mod = await import('./theme');
    expect(get(mod.selectedTheme)).toBe('mint');
  });

  it('falls back to the default when the data-theme attribute is unknown', async () => {
    document.documentElement.setAttribute('data-theme', 'bogus');
    vi.resetModules();
    const mod = await import('./theme');
    expect(get(mod.selectedTheme)).toBe(DEFAULT_THEME);
  });

  it('falls back to the default when no data-theme attribute is present', async () => {
    document.documentElement.removeAttribute('data-theme');
    vi.resetModules();
    const mod = await import('./theme');
    expect(get(mod.selectedTheme)).toBe(DEFAULT_THEME);
  });
});