import { writable, derived } from 'svelte/store';

export interface Theme {
  name: string;
  displayName: string;
  mainColor: string;
}

export const themes: Theme[] = [
  { name: 'indigo', displayName: 'Indigo', mainColor: '#6366f1' },
];

export const selectedTheme = writable<string>('indigo');

export const currentTheme = derived(selectedTheme, ($selectedTheme) => {
  return themes.find((t) => t.name === $selectedTheme) ?? themes[0];
});

export function setTheme(name: string) {
  const theme = themes.find((t) => t.name === name);
  if (theme) {
    selectedTheme.set(name);
    applyTheme(theme);
  }
}

function applyTheme(theme: Theme) {
  const root = document.documentElement;
  if (theme.name === 'indigo') {
    root.style.setProperty('--accent', '#818cf8');
    root.style.setProperty('--accent-strong', '#6366f1');
    root.style.setProperty('--accent-2', '#a78bfa');
  }
}

export function initializeTheme(name: string) {
  const theme = themes.find((t) => t.name === name) ?? themes[0];
  selectedTheme.set(theme.name);
  applyTheme(theme);
}