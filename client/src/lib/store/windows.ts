import { writable, get, type Writable } from 'svelte/store';
import { basename, isWithin } from '$lib/fs/paths';

export type WindowType = 'file' | 'preview' | 'text-preview';

export interface AppWindow {
  id: string;
  // type distinguishes file windows from preview windows
  type: WindowType;
  // name is the display label in the title bar (the folder's name for file windows, image name for preview).
  name: string;
  // rootPath is the allowed root this window belongs to.
  rootPath: string;
  // path is the directory currently opened; it changes as the user navigates.
  path: string;
  x: number;
  y: number;
  width: number;
  height: number;
  zIndex: number;
  minimized: boolean;
  // Preview-specific fields
  previewToken?: string;
  previewPath?: string;
  // For preview windows: the parent file window ID that owns this preview
  parentWindowId?: string;
}

// Window manager backed by a writable store. Clicking a folder icon always
// opens a brand-new window (even for a folder that already has a window open),
// per the file-manager model.
export const windows: Writable<AppWindow[]> = writable([]);

let nextZ = 10;
let windowIdCounter = 0;

// The label for a window's taskbar button and title bar: the root label while
// the root is open, otherwise the basename of the currently opened directory.
// Both the title bar and the taskbar derive from this so they stay in sync as
// the user navigates (navigation updates `path` in the store).
export function displayName(win: AppWindow): string {
  if (win.type === 'preview' || win.type === 'text-preview') {
    return win.name; // For preview windows, name is the file name
  }
  return win.path === win.rootPath ? win.name : basename(win.path);
}

function bringToFront(id: string) {
  nextZ += 1;
  windows.update((list) =>
    list.map((w) => (w.id === id ? { ...w, zIndex: nextZ, minimized: false } : w))
  );
}

function generateWindowId(rootPath: string): string {
  windowIdCounter += 1;
  const randomPart = Math.random().toString(36).slice(2, 9);
  return `${rootPath}-${Date.now()}-${windowIdCounter}-${randomPart}`;
}

export function openWindow(root: { name: string; path: string; rootPath?: string }) {
  windows.update((list) => {
    nextZ += 1;
    const offset = (list.length % 6) * 28;
    const opened: AppWindow = {
      id: generateWindowId(root.path),
      type: 'file',
      name: root.name,
      rootPath: root.rootPath ?? root.path,
      path: root.path,
      x: 90 + offset,
      y: 70 + offset,
      width: 780,
      height: 480,
      zIndex: nextZ,
      minimized: false
    };
    return [...list, opened];
  });
}

// Find or create a preview window for a parent file window.
// Returns the preview window ID.
export function getOrCreatePreviewWindow(parentWindowId: string, imageName: string, imagePath: string, rootPath: string): string {
  let previewId: string | null = null;
  windows.update((list) => {
    // Look for existing preview window for this parent
    const existing = list.find(w => w.type === 'preview' && w.parentWindowId === parentWindowId);
    if (existing) {
      previewId = existing.id;
      // Update the preview window with new image info and bring to front
      nextZ += 1;
      return list.map(w => w.id === existing.id ? { ...w, name: imageName, previewPath: imagePath, zIndex: nextZ, minimized: false } : w);
    }
    // Create new preview window
    nextZ += 1;
    const offset = (list.length % 6) * 28;
    const preview: AppWindow = {
      id: generateWindowId(rootPath),
      type: 'preview',
      name: imageName,
      rootPath,
      path: rootPath, // Preview windows don't navigate, so path stays at root
      x: 90 + offset,
      y: 70 + offset,
      width: 640,
      height: 480,
      zIndex: nextZ,
      minimized: false,
      previewPath: imagePath,
      parentWindowId
    };
    previewId = preview.id;
    return [...list, preview];
  });
  return previewId!;
}

// Get the preview window ID for a parent file window, if it exists.
export function getPreviewWindowForParent(parentWindowId: string): string | null {
  const list = get(windows);
  const preview = list.find(w => w.type === 'preview' && w.parentWindowId === parentWindowId);
  return preview?.id ?? null;
}

// Find or create a text preview window for a parent file window.
// Returns the text preview window ID.
export function getOrCreateTextPreviewWindow(parentWindowId: string, fileName: string, filePath: string, rootPath: string): string {
  let previewId: string | null = null;
  windows.update((list) => {
    // Look for existing text preview window for this parent
    const existing = list.find(w => w.type === 'text-preview' && w.parentWindowId === parentWindowId);
    if (existing) {
      previewId = existing.id;
      // Update the preview window with new file info and bring to front
      nextZ += 1;
      return list.map(w => w.id === existing.id ? { ...w, name: fileName, previewPath: filePath, zIndex: nextZ, minimized: false } : w);
    }
    // Create new text preview window
    nextZ += 1;
    const offset = (list.length % 6) * 28;
    const preview: AppWindow = {
      id: generateWindowId(rootPath),
      type: 'text-preview',
      name: fileName,
      rootPath,
      path: rootPath, // Preview windows don't navigate, so path stays at root
      x: 90 + offset,
      y: 70 + offset,
      width: 700,
      height: 500,
      zIndex: nextZ,
      minimized: false,
      previewPath: filePath,
      parentWindowId
    };
    previewId = preview.id;
    return [...list, preview];
  });
  return previewId!;
}

// Get the text preview window ID for a parent file window, if it exists.
export function getTextPreviewWindowForParent(parentWindowId: string): string | null {
  const list = get(windows);
  const preview = list.find(w => w.type === 'text-preview' && w.parentWindowId === parentWindowId);
  return preview?.id ?? null;
}

// Find all open windows that are currently showing the given path (or a parent of it).
// Returns the window IDs that should be reloaded.
export function findWindowsByPath(targetPath: string): string[] {
  let result: string[] = [];
  windows.update((list) => {
    result = list
      .filter((w) => {
        // Reload if the window's current path is the target path or a parent of it
        // (since changes in a child directory affect the parent's listing)
        return isWithin(targetPath, w.path);
      })
      .map((w) => w.id);
    return list;
  });
  return result;
}

// Trigger reload on all open windows showing the given path.
// This calls the window's internal reload function via a custom event.
export function reloadWindowsForPath(targetPath: string): void {
  const windowIds = findWindowsByPath(targetPath);
  for (const id of windowIds) {
    // Dispatch a custom event that the Window component listens for
    window.dispatchEvent(new CustomEvent('filetoaster:reload', { detail: { windowId: id, path: targetPath } }));
  }
}

export function focusWindow(id: string) {
  bringToFront(id);
}

// Pending "reveal" requests. "Open containing directory" opens a new window at a
// parent folder and asks it to select and scroll to the originating item once it
// has navigated there. The request is recorded before the new window mounts, so
// the window consumes it after its initial navigation.
const pendingReveals: Array<{ parent: string; path: string }> = [];

// requestReveal records that a window navigating to `parent` should reveal `path`.
export function requestReveal(parent: string, path: string): void {
  pendingReveals.push({ parent, path });
}

// takeReveal consumes (if any) the pending reveal for a window that just
// navigated to `parent`, returning the path to select or null.
export function takeReveal(parent: string): string | null {
  const idx = pendingReveals.findIndex((r) => r.parent === parent);
  if (idx === -1) return null;
  const [request] = pendingReveals.splice(idx, 1);
  return request.path;
}

// isActiveWindow reports whether `id` is the window that should receive
// keyboard shortcuts: the top-most window that is not minimized. Shortcuts are
// per window, so only this one reacts to arrows / Enter / ctrl+alt bindings and
// the other open file windows are left untouched.
export function isActiveWindow(id: string): boolean {
  const visible = get(windows).filter((w) => !w.minimized);
  if (visible.length === 0) return false;
  const top = visible.reduce((a, b) => (b.zIndex >= a.zIndex ? b : a));
  return top.id === id;
}

export function closeWindow(id: string) {
  windows.update((list) => list.filter((w) => w.id !== id));
}

export function updateWindow(id: string, patch: Partial<AppWindow>) {
  windows.update((list) =>
    list.map((w) => (w.id === id ? { ...w, ...patch } : w))
  );
}

export function toggleMinimize(id: string) {
  windows.update((list) =>
    list.map((w) => (w.id === id ? { ...w, minimized: !w.minimized } : w))
  );
}