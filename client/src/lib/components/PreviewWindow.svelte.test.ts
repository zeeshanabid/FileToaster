import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, tick } from '@testing-library/svelte';
import { windows } from '$lib/store/windows';
import { setPreviewConfig } from '$lib/store/preview';
import PreviewWindow from '$lib/components/PreviewWindow.svelte';
import { previewFile, isVideoFile, isImageFile } from '$lib/fs/api';

vi.mock('$lib/fs/api', async () => {
  const actual = await vi.importActual('$lib/fs/api');
  return {
    ...actual,
    previewFile: vi.fn()
  };
});

const mockPreviewFile = vi.mocked(previewFile);

describe('PreviewWindow', () => {
  let testId = 0;

  const createMockWin = (overrides = {}) => {
    testId++;
    return {
      id: `preview-${testId}`,
      type: 'preview' as const,
      name: 'test.jpg',
      rootPath: '/root',
      path: '/root',
      x: 100,
      y: 100,
      width: 640,
      height: 480,
      zIndex: 10,
      minimized: false,
      previewPath: '/root/test.jpg',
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
    windows.set([]);
  });

  it('renders loading state initially', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    expect(screen.getByText('Loading…')).toBeInTheDocument();
  });

  it('shows title with file name', () => {
    const mockWin = createMockWin({ name: 'my-image.png', previewPath: '/root/my-image.png' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    const titles = screen.getAllByText('my-image.png');
    expect(titles.length).toBeGreaterThanOrEqual(1);
  });

  it('has close button', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    const closeButtons = screen.getAllByLabelText('Close');
    expect(closeButtons.length).toBeGreaterThanOrEqual(1);
  });

  it('has minimize button', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    const minimizeButtons = screen.getAllByLabelText('Minimize');
    expect(minimizeButtons.length).toBeGreaterThanOrEqual(1);
  });

  it('renders window with correct aria-label', () => {
    const mockWin = createMockWin({ name: 'test.jpg', previewPath: '/root/test.jpg' });
    windows.set([mockWin]);

    const { container } = render(PreviewWindow, { window: mockWin });
    const dialog = container.querySelector('[role="dialog"]');
    expect(dialog).toHaveAttribute('aria-label', 'test.jpg');
  });

  it('calls previewFile when previewPath is provided', async () => {
    const mockWin = createMockWin({ name: 'test.jpg', previewPath: '/root/test.jpg' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.jpg');
    });
  });

  it('renders video for video file extension', async () => {
    const mockWin = createMockWin({ name: 'test.mp4', previewPath: '/root/test.mp4' });
    windows.set([mockWin]);

    const { container } = render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      const video = container.querySelector('video');
      expect(video).toBeInTheDocument();
      expect(video).toHaveAttribute('src', '/preview/test-token-123');
    }, { timeout: 5000 });
  });

  it('updates when preview-update event received for same parent', async () => {
    const mockWin = createMockWin({ name: 'first.jpg', previewPath: '/root/first.jpg' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/first.jpg');
    });

    mockPreviewFile.mockResolvedValue('new-token-456');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/second.jpg' }
    });
    window.dispatchEvent(event);
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/second.jpg');
    });
  });

  it('ignores preview-update event for different parent window', async () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.jpg');
    });

    mockPreviewFile.mockResolvedValue('other-token');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'other-window', path: '/root/other.jpg' }
    });
    window.dispatchEvent(event);
    
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('handles Escape key to close window', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    const { container } = render(PreviewWindow, { window: mockWin });
    const dialog = container.querySelector('[role="dialog"]');
    expect(dialog).toBeInTheDocument();

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('ignores preview-update event for text files', async () => {
    // PreviewWindow should not load text files
    const mockWin = createMockWin({ name: 'test.jpg', previewPath: '/root/test.jpg' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/test.jpg');
    });

    // Dispatch event for a text file - should be ignored
    mockPreviewFile.mockResolvedValue('text-token-999');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/document.txt' }
    });
    window.dispatchEvent(event);
    
    // Should not call previewFile for text file
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });

  it('handles preview-update event for image files', async () => {
    const mockWin = createMockWin({ name: 'first.jpg', previewPath: '/root/first.jpg' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/first.jpg');
    });

    // Dispatch event for another image - should be handled
    mockPreviewFile.mockResolvedValue('second-token-456');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/second.png' }
    });
    window.dispatchEvent(event);
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/second.png');
    });
  });

  it('handles preview-update event for video files', async () => {
    const mockWin = createMockWin({ name: 'first.mp4', previewPath: '/root/first.mp4' });
    windows.set([mockWin]);

    render(PreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/first.mp4');
    });

    // Dispatch event for another video - should be handled
    mockPreviewFile.mockResolvedValue('video-token-789');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/second.webm' }
    });
    window.dispatchEvent(event);
    
    await waitFor(() => {
      expect(mockPreviewFile).toHaveBeenCalledWith('/root/second.webm');
    });
  });
});