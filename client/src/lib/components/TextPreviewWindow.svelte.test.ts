import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, cleanup } from '@testing-library/svelte';
import { windows } from '$lib/store/windows';
import { setPreviewConfig } from '$lib/store/preview';
import TextPreviewWindow from '$lib/components/TextPreviewWindow.svelte';
import { previewFile, isTextFile } from '$lib/fs/api';

vi.mock('$lib/fs/api', async () => {
  const actual = await vi.importActual('$lib/fs/api');
  return {
    ...actual,
    previewFile: vi.fn()
  };
});

const mockPreviewFile = vi.mocked(previewFile);

describe('TextPreviewWindow', () => {
  let testId = 0;

  const createMockWin = (overrides = {}) => {
    testId++;
    return {
      id: `text-preview-${testId}`,
      type: 'text-preview' as const,
      name: 'test.txt',
      rootPath: '/root',
      path: '/root',
      x: 100,
      y: 100,
      width: 640,
      height: 480,
      zIndex: 10,
      minimized: false,
      previewPath: '/root/test.txt',
      parentWindowId: 'file-window-1',
      ...overrides
    };
  };

  beforeEach(() => {
    vi.clearAllMocks();
    mockPreviewFile.mockResolvedValue('test-token-123');
    windows.set([]);
    setPreviewConfig({
      textExtensions: new Set(['txt', 'md']),
      imageExtensions: new Set(['jpg', 'png']),
      videoExtensions: new Set(['mp4', 'webm', 'mov'])
    });
  });

  afterEach(() => {
    cleanup();
    windows.set([]);
  });

  it('renders loading state initially', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });
    
    expect(screen.getByText('Loading file…')).toBeInTheDocument();
  });

  it('calls previewFile when previewPath is provided', async () => {
    const mockWin = createMockWin({ name: 'test.txt', previewPath: '/root/test.txt' });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.txt');
    });
  });

  it('ignores preview-update event for image files', async () => {
    // TextPreviewWindow should not load image files
    const mockWin = createMockWin({ name: 'test.txt', previewPath: '/root/test.txt' });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.txt');
    });

    // Dispatch event for an image file - should be ignored
    mockPreviewFile.mockResolvedValue('image-token-999');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/image.jpg' }
    });
    window.dispatchEvent(event);
    
    // Should not call previewFile for image file
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('ignores preview-update event for video files', async () => {
    // TextPreviewWindow should not load video files
    const mockWin = createMockWin({ name: 'test.txt', previewPath: '/root/test.txt' });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.txt');
    });

    // Dispatch event for a video file - should be ignored
    mockPreviewFile.mockResolvedValue('video-token-999');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/video.mp4' }
    });
    window.dispatchEvent(event);
    
    // Should not call previewFile for video file
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('handles preview-update event for text files', async () => {
    const mockWin = createMockWin({ name: 'first.txt', previewPath: '/root/first.txt' });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/first.txt');
    });

    // Dispatch event for another text file - should be handled
    mockPreviewFile.mockResolvedValue('second-token-456');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/second.md' }
    });
    window.dispatchEvent(event);
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/second.md');
    });
  });

  it('handles Escape key to close window', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    const { container } = render(TextPreviewWindow, { window: mockWin });
    const dialog = container.querySelector('[role="dialog"]');
    expect(dialog).toBeInTheDocument();

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));

    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('shows the edit button for local files', async () => {
    const mockWin = createMockWin({ name: 'test.txt', previewPath: '/root/test.txt' });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });

    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.txt');
    });
    expect(screen.getByLabelText('Edit')).toBeInTheDocument();
  });

  it('hides the edit button for s3 files (saving is local-only)', async () => {
    const mockWin = createMockWin({
      name: 'test.txt',
      rootPath: '/__s3__/mybucket',
      path: '/__s3__/mybucket',
      previewPath: '/__s3__/mybucket/docs/test.txt'
    });
    windows.set([mockWin]);

    render(TextPreviewWindow, { window: mockWin });

    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/__s3__/mybucket/docs/test.txt');
    });
    expect(screen.queryByLabelText('Edit')).not.toBeInTheDocument();
  });
});