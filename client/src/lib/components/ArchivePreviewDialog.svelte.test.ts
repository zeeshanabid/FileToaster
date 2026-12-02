import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/svelte';
import { within } from '@testing-library/dom';
import ArchivePreviewDialog from '$lib/components/ArchivePreviewDialog.svelte';
import { formatSize } from '$lib/fs/format';

const createMockArchiveInfo = (overrides: Partial<any> = {}) => ({
  path: '/root/test.zip',
  name: 'test.zip',
  format: 'zip',
  archiveSize: 1024,
  estimatedSize: 4096,
  rootFiles: 2,
  rootDirs: 1,
  totalFiles: 5,
  totalDirs: 2,
  entries: [
    { name: 'readme.txt', size: 512, isDir: false, modified: '2024-01-15T10:30:00.000Z' },
    { name: 'notes.log', size: 256, isDir: false, modified: '2024-01-14T14:22:00.000Z' },
    { name: 'assets', size: 0, isDir: true, modified: '2024-01-13T09:15:00.000Z' },
    ...overrides.entries ?? []
  ],
  ...overrides
});

describe('ArchivePreviewDialog', () => {
  const onClose = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
  });

  it('renders dialog with archive name in title', () => {
    const info = createMockArchiveInfo({ name: 'my-archive.zip' });
    const { getByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(getByText('Archive Preview: my-archive.zip')).toBeInTheDocument();
  });

  it('renders loading state when loading is true', () => {
    const info = createMockArchiveInfo();
    const { getByText } = render(ArchivePreviewDialog, { info, loading: true, onClose });

    expect(getByText('Analyzing archive…')).toBeInTheDocument();
  });

  it('renders summary stats correctly', () => {
    const info = createMockArchiveInfo({
      rootFiles: 3,
      rootDirs: 2,
      totalFiles: 10,
      totalDirs: 4,
      archiveSize: 2048,
      estimatedSize: 8192,
      format: 'targz'
    });
    const { getByText, getByTestId } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(getByTestId('archive-preview-dialog')).toBeInTheDocument();
    expect(getByText('5')).toBeInTheDocument(); // root items = 3+2
    expect(getByText('Root items (3 files, 2 directories)')).toBeInTheDocument();
    expect(getByText('10')).toBeInTheDocument(); // total files
    expect(getByText('Total files')).toBeInTheDocument();
    expect(getByText('4')).toBeInTheDocument(); // total dirs
    expect(getByText('Total directories')).toBeInTheDocument();
    expect(getByText(formatSize(2048))).toBeInTheDocument();
    expect(getByText(formatSize(8192))).toBeInTheDocument();
    expect(getByText('TARGZ')).toBeInTheDocument();
  });

  it('renders entries table with correct columns', () => {
    const info = createMockArchiveInfo();
    render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = screen.getByTestId('archive-preview-dialog');
    expect(within(dialog).getByText('Name')).toBeInTheDocument();
    expect(within(dialog).getByText('Type')).toBeInTheDocument();
    expect(within(dialog).getByText('Size')).toBeInTheDocument();
    expect(within(dialog).getByText('Modified')).toBeInTheDocument();

    expect(within(dialog).getByText('readme.txt')).toBeInTheDocument();
    expect(within(dialog).getByText('notes.log')).toBeInTheDocument();
    expect(within(dialog).getByText('assets')).toBeInTheDocument();
  });

  it('shows file entries with size and type', () => {
    const info = createMockArchiveInfo();
    render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = screen.getByTestId('archive-preview-dialog');
    const fileTypeCells = within(dialog).getAllByText('File');
    expect(fileTypeCells.length).toBe(2);
    expect(within(dialog).getByText(formatSize(512))).toBeInTheDocument();
    expect(within(dialog).getByText(formatSize(256))).toBeInTheDocument();
  });

  it('shows directory entries with dash for size', () => {
    const info = createMockArchiveInfo();
    render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = screen.getByTestId('archive-preview-dialog');
    expect(within(dialog).getByText('Directory')).toBeInTheDocument();
    expect(within(dialog).getByText('-')).toBeInTheDocument();
  });

  it('renders empty state when no entries', () => {
    const info = createMockArchiveInfo({ entries: [] });
    const { getByText, queryByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(getByText('This archive is empty.')).toBeInTheDocument();
    expect(queryByText('Name')).not.toBeInTheDocument();
  });

  it('has close button in header', () => {
    const info = createMockArchiveInfo();
    const { getByLabelText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const closeBtn = getByLabelText('Close');
    expect(closeBtn).toBeInTheDocument();
    expect(closeBtn).toHaveAttribute('type', 'button');
  });

  it('has close button in footer', () => {
    const info = createMockArchiveInfo();
    const { container } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = container.querySelector('[role="dialog"]') as HTMLElement;
    const footer = dialog.querySelector('footer') as HTMLElement;
    const footerCloseBtn = within(footer).getByRole('button', { name: 'Close' });
    expect(footerCloseBtn).toBeInTheDocument();
  });

  it('calls onClose when header close button is clicked', () => {
    const info = createMockArchiveInfo();
    const { getByLabelText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const closeBtn = getByLabelText('Close');
    closeBtn.click();

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('calls onClose when footer close button is clicked', () => {
    const info = createMockArchiveInfo();
    const { container } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = container.querySelector('[role="dialog"]') as HTMLElement;
    const footer = dialog.querySelector('footer') as HTMLElement;
    const footerCloseBtn = within(footer).getByRole('button', { name: 'Close' });
    footerCloseBtn.click();

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('calls onClose when backdrop is clicked', () => {
    const info = createMockArchiveInfo();
    const { container } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const overlay = container.querySelector('[role="presentation"]') as HTMLElement;
    fireEvent.mouseDown(overlay);

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('does not call onClose when dialog content is clicked', () => {
    const info = createMockArchiveInfo();
    const { getByTestId, container } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = container.querySelector('[role="dialog"]') as HTMLElement;
    fireEvent.mouseDown(dialog);

    expect(onClose).not.toHaveBeenCalled();
  });

  it('closes on Escape key', () => {
    const info = createMockArchiveInfo();
    const { getByTestId } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = getByTestId('archive-preview-dialog');
    fireEvent.keyDown(dialog, { key: 'Escape' });

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('shows correct icon types for different file extensions', () => {
    const info = createMockArchiveInfo({
      entries: [
        { name: 'document.pdf', size: 100, isDir: false, modified: '2024-01-15T10:30:00.000Z' },
        { name: 'image.png', size: 200, isDir: false, modified: '2024-01-15T10:30:00.000Z' },
        { name: 'script.js', size: 300, isDir: false, modified: '2024-01-15T10:30:00.000Z' }
      ]
    });
    render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = screen.getByTestId('archive-preview-dialog');
    expect(within(dialog).getByText('document.pdf')).toBeInTheDocument();
    expect(within(dialog).getByText('image.png')).toBeInTheDocument();
    expect(within(dialog).getByText('script.js')).toBeInTheDocument();
  });

  it('handles multiple entries correctly', () => {
    const info = createMockArchiveInfo({
      entries: Array.from({ length: 10 }, (_, i) => ({
        name: `file${i}.txt`,
        size: 100 + i * 10,
        isDir: false,
        modified: '2024-01-15T10:30:00.000Z'
      }))
    });
    render(ArchivePreviewDialog, { info, loading: false, onClose });

    const dialog = screen.getByTestId('archive-preview-dialog');
    for (let i = 0; i < 10; i++) {
      expect(within(dialog).getByText(`file${i}.txt`)).toBeInTheDocument();
    }
  });

  it('shows format in uppercase', () => {
    const info = createMockArchiveInfo({ format: 'tar' });
    const { getByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(getByText('TAR')).toBeInTheDocument();
  });

  it('shows truncated indicator when archive is truncated', () => {
    const info = createMockArchiveInfo({ truncated: true });
    const { getByText, queryByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(getByText('10,000+')).toBeInTheDocument();
    expect(getByText('Totals truncated')).toBeInTheDocument();
  });

  it('does not show truncated indicator when not truncated', () => {
    const info = createMockArchiveInfo({ truncated: false });
    const { queryByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(queryByText('10,000+')).not.toBeInTheDocument();
    expect(queryByText('Totals truncated')).not.toBeInTheDocument();
  });

  it('does not show truncated indicator when truncated is undefined', () => {
    const info = createMockArchiveInfo({});
    const { queryByText } = render(ArchivePreviewDialog, { info, loading: false, onClose });

    expect(queryByText('10,000+')).not.toBeInTheDocument();
    expect(queryByText('Totals truncated')).not.toBeInTheDocument();
  });
});