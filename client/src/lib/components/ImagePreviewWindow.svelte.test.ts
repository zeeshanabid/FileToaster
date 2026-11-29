import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/svelte';
import { windows } from '$lib/store/windows';
import ImagePreviewWindow from '$lib/components/ImagePreviewWindow.svelte';
import { previewFile } from '$lib/fs/api';

vi.mock('$lib/fs/api', () => ({
  previewFile: vi.fn()
}));

const mockPreviewFile = vi.mocked(previewFile);

describe('ImagePreviewWindow', () => {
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
  });

  afterEach(() => {
    windows.set([]);
  });

  it('renders loading state initially', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    expect(screen.getByText('Loading image…')).toBeInTheDocument();
  });

  it('shows title with image name', () => {
    const mockWin = createMockWin({ name: 'my-image.png', previewPath: '/root/my-image.png' });
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    const titles = screen.getAllByText('my-image.png');
    expect(titles.length).toBeGreaterThanOrEqual(1);
  });

  it('has close button', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    const closeButtons = screen.getAllByLabelText('Close');
    expect(closeButtons.length).toBeGreaterThanOrEqual(1);
  });

  it('has minimize button', () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    const minimizeButtons = screen.getAllByLabelText('Minimize');
    expect(minimizeButtons.length).toBeGreaterThanOrEqual(1);
  });

  it('renders image after successful load', async () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      const img = screen.getByAltText('test.jpg');
      expect(img).toHaveAttribute('src', '/preview/test-token-123');
    });
  });

  it('updates title when preview-update event received for same parent', async () => {
    const mockWin = createMockWin({ name: 'first.jpg', previewPath: '/root/first.jpg' });
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      const img = screen.getByAltText('first.jpg');
      expect(img).toHaveAttribute('src', '/preview/test-token-123');
    });

    // Simulate preview-update event with new image
    mockPreviewFile.mockResolvedValue('new-token-456');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'file-window-1', path: '/root/second.jpg' }
    });
    window.dispatchEvent(event);
    
    await waitFor(() => {
      const titles = screen.getAllByText('second.jpg');
      expect(titles.length).toBeGreaterThanOrEqual(1);
    });
  });

  it('ignores preview-update event for different parent window', async () => {
    const mockWin = createMockWin();
    windows.set([mockWin]);

    render(ImagePreviewWindow, { window: mockWin });
    
    await waitFor(() => {
      const img = screen.getByAltText('test.jpg');
      expect(img).toHaveAttribute('src', '/preview/test-token-123');
    });

    // Simulate preview-update event for different parent window
    mockPreviewFile.mockResolvedValue('other-token');
    const event = new CustomEvent('filetoaster:preview-update', {
      detail: { windowId: 'other-window', path: '/root/other.jpg' }
    });
    window.dispatchEvent(event);
    
    // Should not call previewFile again
    expect(mockPreviewFile).toHaveBeenCalledTimes(1);
  });
});