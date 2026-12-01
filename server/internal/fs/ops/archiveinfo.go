// Package ops holds the fileset operations the task engine runs. Each operation
// is a pure function over resolved paths so it can be unit-tested without the
// network or the pool.
package ops

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"filetoaster/internal/fs"
)

var ArchiveInfoUnsupportedFormat = errors.New("this file type is not supported; supported: zip, tar.gz, tar")

type ArchiveEntry struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	IsDir    bool   `json:"isDir"`
	Modified string `json:"modified"`
}

type ArchiveInfo struct {
	Path             string         `json:"path"`
	Name             string         `json:"name"`
	Format           string         `json:"format"`
	ArchiveSize      int64          `json:"archiveSize"`
	EstimatedSize    int64          `json:"estimatedSize"`
	RootFiles        int            `json:"rootFiles"`
	RootDirs         int            `json:"rootDirs"`
	TotalFiles       int            `json:"totalFiles"`
	TotalDirs        int            `json:"totalDirs"`
	Entries          []ArchiveEntry `json:"entries"`
}

func ArchiveInfoResolve(roots *fs.Roots, path string) (*ArchiveInfo, error) {
	archive, err := roots.Resolve(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(archive)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %q", ArchiveInfoUnsupportedFormat, filepath.Base(archive))
	}

	format := decompressFormat(filepath.Base(archive))
	if format == "" {
		return nil, ArchiveInfoUnsupportedFormat
	}

	var entries []ArchiveEntry
	var estimatedSize int64
	var totalFiles, totalDirs int
	var rootFiles, rootDirs int

	switch format {
	case formatZip:
		entries, estimatedSize, totalFiles, totalDirs, rootFiles, rootDirs, err = readZipArchiveInfo(archive)
	case formatTargz:
		entries, estimatedSize, totalFiles, totalDirs, rootFiles, rootDirs, err = readTarArchiveInfo(archive, true)
	case formatTar:
		entries, estimatedSize, totalFiles, totalDirs, rootFiles, rootDirs, err = readTarArchiveInfo(archive, false)
	default:
		return nil, ArchiveInfoUnsupportedFormat
	}
	if err != nil {
		return nil, err
	}

	return &ArchiveInfo{
		Path:          archive,
		Name:          filepath.Base(archive),
		Format:        format,
		ArchiveSize:   info.Size(),
		EstimatedSize: estimatedSize,
		RootFiles:     rootFiles,
		RootDirs:      rootDirs,
		TotalFiles:    totalFiles,
		TotalDirs:     totalDirs,
		Entries:       entries,
	}, nil
}

func readZipArchiveInfo(archive string) ([]ArchiveEntry, int64, int, int, int, int, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}

	var entries []ArchiveEntry
	var estimatedSize int64
	var totalFiles, totalDirs int
	var rootFiles, rootDirs int

	for _, zf := range zr.File {
		name := strings.TrimSuffix(zf.Name, "/")
		dir := filepath.Dir(name)
		isRootLevel := dir == "."
		modified := zf.Modified.Format("2006-01-02 15:04:05")

		if strings.HasSuffix(zf.Name, "/") {
			totalDirs++
			if isRootLevel {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: name, IsDir: true, Modified: modified})
			}
			continue
		}
		totalFiles++
		estimatedSize += int64(zf.UncompressedSize64)
		if isRootLevel {
			rootFiles++
			entries = append(entries, ArchiveEntry{Name: name, Size: int64(zf.UncompressedSize64), IsDir: false, Modified: modified})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})

	return entries, estimatedSize, totalFiles, totalDirs, rootFiles, rootDirs, nil
}

func readTarArchiveInfo(archive string, gzipped bool) ([]ArchiveEntry, int64, int, int, int, int, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	defer f.Close()

	var r io.Reader = f
	if gzipped {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, 0, 0, 0, 0, 0, err
		}
		defer gz.Close()
		r = gz
	}

	tr := tar.NewReader(r)

	var entries []ArchiveEntry
	var estimatedSize int64
	var totalFiles, totalDirs int
	var rootFiles, rootDirs int

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, 0, 0, 0, 0, err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			totalDirs++
			name := strings.TrimSuffix(hdr.Name, "/")
			if filepath.Dir(name) == "." {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: name, IsDir: true, Modified: hdr.ModTime.Format("2006-01-02 15:04:05")})
			}
		case tar.TypeReg, tar.TypeRegA:
			totalFiles++
			estimatedSize += hdr.Size
			name := strings.TrimSuffix(hdr.Name, "/")
			if filepath.Dir(name) == "." {
				rootFiles++
				entries = append(entries, ArchiveEntry{Name: name, Size: hdr.Size, IsDir: false, Modified: hdr.ModTime.Format("2006-01-02 15:04:05")})
			}
		default:
			// Skip non-regular, non-directory entries
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})

	return entries, estimatedSize, totalFiles, totalDirs, rootFiles, rootDirs, nil
}