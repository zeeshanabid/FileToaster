import { writable, derived } from 'svelte/store';

export interface Theme {
  name: string;
  displayName: string;
  mainColor: string;
}

/**
 * Fallback theme used when the server reports an unknown or missing theme name.
 */
export const DEFAULT_THEME = 'indigo';

/**
 * Theme list in display order. Indigo is listed last so it sits at the bottom
 * of the themes popover.
 *
 * The theme colours themselves live in app.css under `:root[data-theme='...']`
 * selectors. This store only tracks which theme is active and toggles the
 * `data-theme` attribute on <html>; the server bakes that attribute into the
 * served index.html from the config file so the first paint already uses the
 * configured theme (no flash of the default while /api/config resolves).
 */
export const themes: Theme[] = [
  { name: 'orange', displayName: 'Orange', mainColor: '#ea580c' },
  { name: 'maroon', displayName: 'Maroon', mainColor: '#9e2a2b' },
  { name: 'mint', displayName: 'Mint', mainColor: '#0d7f5a' },
  { name: 'indigo', displayName: 'Indigo', mainColor: '#6366f1' },
];

/**
 * The theme applied on first render: read back the `data-theme` attribute the
 * server injected into <html> from the config file. Falls back to the default
 * when the attribute is missing or unknown (e.g. an older server build, or
 * during prerender where there is no DOM).
 */
function initialThemeName(): string {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.getAttribute('data-theme');
    if (attr && themes.some((t) => t.name === attr)) {
      return attr;
    }
  }
  return DEFAULT_THEME;
}

export const selectedTheme = writable<string>(initialThemeName());

export const currentTheme = derived(selectedTheme, ($selectedTheme) => {
  return resolveTheme($selectedTheme);
});

export function getTheme(name: string): Theme {
  return themes.find((t) => t.name === name) ?? themes[0];
}

export function resolveTheme(name: string): Theme {
  return themes.find((t) => t.name === name) ?? getTheme(DEFAULT_THEME);
}

export function setTheme(name: string) {
  const theme = themes.find((t) => t.name === name);
  if (theme) {
    selectedTheme.set(theme.name);
    applyTheme(theme);
  }
}

function applyTheme(theme: Theme) {
  document.documentElement.setAttribute('data-theme', theme.name);
}

export function initializeTheme(name: string) {
  const resolved = resolveTheme(name);
  selectedTheme.set(resolved.name);
  applyTheme(resolved);
}