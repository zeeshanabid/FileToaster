import { describe, it, expect } from 'vitest';
import {
  getPreviewConfig,
  isTextFile,
  isImageFile,
  isVideoFile,
  isPreviewableFile,
  DEFAULT_TEXT_EXTENSIONS,
  DEFAULT_IMAGE_EXTENSIONS,
  DEFAULT_VIDEO_EXTENSIONS,
  type UploadConfig,
  type PreviewConfig,
} from '$lib/fs/api';

describe('Preview Config', () => {
  const mockConfig: UploadConfig = {
    uploadChunkSize: 4 << 20,
    maxConcurrentChunkUploads: 4,
    previewTextExtensions: ['txt', 'md', 'json', 'go', 'py', 'rs'],
    previewImageExtensions: ['jpg', 'png', 'gif', 'webp', 'svg'],
    previewVideoExtensions: ['mp4', 'webm', 'mov'],
    theme: 'indigo',
  };

  describe('getPreviewConfig', () => {
    it('converts extension arrays to lowercase Sets', () => {
      const config = getPreviewConfig(mockConfig);

      expect(config.textExtensions).toBeInstanceOf(Set);
      expect(config.imageExtensions).toBeInstanceOf(Set);

      // Check all are lowercase
      for (const ext of config.textExtensions) {
        expect(ext).toBe(ext.toLowerCase());
      }
      for (const ext of config.imageExtensions) {
        expect(ext).toBe(ext.toLowerCase());
      }
    });

    it('handles mixed case input', () => {
      const configWithMixedCase: UploadConfig = {
        ...mockConfig,
        previewTextExtensions: ['TXT', 'Md', 'JSON'],
        previewImageExtensions: ['JPG', 'Png'],
      };
      const config = getPreviewConfig(configWithMixedCase);

      expect(config.textExtensions.has('txt')).toBe(true);
      expect(config.textExtensions.has('md')).toBe(true);
      expect(config.textExtensions.has('json')).toBe(true);
      expect(config.imageExtensions.has('jpg')).toBe(true);
      expect(config.imageExtensions.has('png')).toBe(true);
    });

    it('deduplicates extensions', () => {
      const configWithDupes: UploadConfig = {
        ...mockConfig,
        previewTextExtensions: ['txt', 'TXT', 'md', 'MD'],
        previewImageExtensions: ['jpg', 'JPG'],
      };
      const config = getPreviewConfig(configWithDupes);

      expect(config.textExtensions.size).toBe(2); // txt, md
      expect(config.imageExtensions.size).toBe(1); // jpg
    });
  });

  describe('isTextFile', () => {
    const config = getPreviewConfig(mockConfig);

    it('returns true for known text extensions', () => {
      expect(isTextFile('test.txt', config)).toBe(true);
      expect(isTextFile('readme.md', config)).toBe(true);
      expect(isTextFile('config.json', config)).toBe(true);
      expect(isTextFile('main.go', config)).toBe(true);
      expect(isTextFile('script.py', config)).toBe(true);
      expect(isTextFile('lib.rs', config)).toBe(true);
    });

    it('returns false for unknown extensions', () => {
      expect(isTextFile('image.jpg', config)).toBe(false);
      expect(isTextFile('data.bin', config)).toBe(false);
      expect(isTextFile('archive.zip', config)).toBe(false);
      expect(isTextFile('document.pdf', config)).toBe(false);
    });

    it('handles case insensitivity', () => {
      expect(isTextFile('TEST.TXT', config)).toBe(true);
      expect(isTextFile('Readme.MD', config)).toBe(true);
      expect(isTextFile('Config.Json', config)).toBe(true);
    });

    it('handles files without extension', () => {
      expect(isTextFile('README', config)).toBe(false);
      expect(isTextFile('Makefile', config)).toBe(false);
    });

    it('handles hidden files', () => {
      expect(isTextFile('.gitignore', config)).toBe(false); // not in our test config
      expect(isTextFile('.env', config)).toBe(false);
    });
  });

  describe('isImageFile', () => {
    const config = getPreviewConfig(mockConfig);

    it('returns true for known image extensions', () => {
      expect(isImageFile('photo.jpg', config)).toBe(true);
      expect(isImageFile('image.png', config)).toBe(true);
      expect(isImageFile('animation.gif', config)).toBe(true);
      expect(isImageFile('modern.webp', config)).toBe(true);
      expect(isImageFile('icon.svg', config)).toBe(true);
    });

    it('returns false for non-image files', () => {
      expect(isImageFile('document.txt', config)).toBe(false);
      expect(isImageFile('script.py', config)).toBe(false);
      expect(isImageFile('data.json', config)).toBe(false);
    });

    it('handles case insensitivity', () => {
      expect(isImageFile('PHOTO.JPG', config)).toBe(true);
      expect(isImageFile('Image.PNG', config)).toBe(true);
    });
  });

  describe('isVideoFile', () => {
    const config = getPreviewConfig(mockConfig);

    it('returns true for known video extensions', () => {
      expect(isVideoFile('video.mp4', config)).toBe(true);
      expect(isVideoFile('movie.webm', config)).toBe(true);
      expect(isVideoFile('clip.mov', config)).toBe(true);
    });

    it('returns false for non-video files', () => {
      expect(isVideoFile('document.txt', config)).toBe(false);
      expect(isVideoFile('image.jpg', config)).toBe(false);
      expect(isVideoFile('data.json', config)).toBe(false);
    });

    it('handles case insensitivity', () => {
      expect(isVideoFile('VIDEO.MP4', config)).toBe(true);
      expect(isVideoFile('Movie.WEBM', config)).toBe(true);
    });
  });

  describe('isPreviewableFile', () => {
    const config = getPreviewConfig(mockConfig);

    it('returns true for text files', () => {
      expect(isPreviewableFile('test.txt', config)).toBe(true);
      expect(isPreviewableFile('readme.md', config)).toBe(true);
      expect(isPreviewableFile('config.json', config)).toBe(true);
    });

    it('returns true for image files', () => {
      expect(isPreviewableFile('photo.jpg', config)).toBe(true);
      expect(isPreviewableFile('image.png', config)).toBe(true);
      expect(isPreviewableFile('icon.svg', config)).toBe(true);
    });

    it('returns true for video files', () => {
      expect(isPreviewableFile('video.mp4', config)).toBe(true);
      expect(isPreviewableFile('movie.webm', config)).toBe(true);
      expect(isPreviewableFile('clip.mov', config)).toBe(true);
    });

    it('returns false for non-previewable files', () => {
      expect(isPreviewableFile('archive.zip', config)).toBe(false);
      expect(isPreviewableFile('binary.exe', config)).toBe(false);
      expect(isPreviewableFile('document.pdf', config)).toBe(false);
    });
  });

  describe('DEFAULT constants', () => {
    it('DEFAULT_TEXT_EXTENSIONS contains expected extensions', () => {
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('txt');
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('md');
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('json');
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('go');
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('py');
      expect(DEFAULT_TEXT_EXTENSIONS).toContain('rs');
    });

    it('DEFAULT_IMAGE_EXTENSIONS contains expected extensions', () => {
      expect(DEFAULT_IMAGE_EXTENSIONS).toContain('jpg');
      expect(DEFAULT_IMAGE_EXTENSIONS).toContain('png');
      expect(DEFAULT_IMAGE_EXTENSIONS).toContain('gif');
      expect(DEFAULT_IMAGE_EXTENSIONS).toContain('webp');
      expect(DEFAULT_IMAGE_EXTENSIONS).toContain('svg');
    });

    it('DEFAULT_VIDEO_EXTENSIONS contains expected extensions', () => {
      expect(DEFAULT_VIDEO_EXTENSIONS).toContain('mp4');
      expect(DEFAULT_VIDEO_EXTENSIONS).toContain('webm');
      expect(DEFAULT_VIDEO_EXTENSIONS).toContain('mov');
      expect(DEFAULT_VIDEO_EXTENSIONS).toContain('mkv');
      expect(DEFAULT_VIDEO_EXTENSIONS).toContain('avi');
    });

    it('all default extensions are lowercase', () => {
      for (const ext of DEFAULT_TEXT_EXTENSIONS) {
        expect(ext).toBe(ext.toLowerCase());
      }
      for (const ext of DEFAULT_IMAGE_EXTENSIONS) {
        expect(ext).toBe(ext.toLowerCase());
      }
      for (const ext of DEFAULT_VIDEO_EXTENSIONS) {
        expect(ext).toBe(ext.toLowerCase());
      }
    });
  });

  describe('PreviewConfig type', () => {
    it('can be created with Sets', () => {
      const previewConfig: PreviewConfig = {
        textExtensions: new Set(['txt', 'md']),
        imageExtensions: new Set(['jpg', 'png']),
        videoExtensions: new Set(['mp4', 'webm']),
      };

      expect(previewConfig.textExtensions.has('txt')).toBe(true);
      expect(previewConfig.imageExtensions.has('jpg')).toBe(true);
      expect(previewConfig.videoExtensions.has('mp4')).toBe(true);
    });
  });
});