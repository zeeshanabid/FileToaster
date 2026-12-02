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
	Path          string         `json:"path"`
	Name          string         `json:"name"`
	Format        string         `json:"format"`
	ArchiveSize   int64          `json:"archiveSize"`
	EstimatedSize int64          `json:"estimatedSize"`
	RootFiles     int            `json:"rootFiles"`
	RootDirs      int            `json:"rootDirs"`
	TotalFiles    int            `json:"totalFiles"`
	TotalDirs     int            `json:"totalDirs"`
	Entries       []ArchiveEntry `json:"entries"`
	Truncated     bool           `json:"truncated"`
}

// entryData is used internally for collecting archive entries during analysis.
type entryData struct {
	name     string
	isDir    bool
	size     int64
	modified string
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

	truncated := totalFiles+totalDirs >= 10000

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
		Truncated:     truncated,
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

	const maxEntries = 10000

	entries := make([]ArchiveEntry, 0)
	var estimatedSize int64
	var totalFiles, totalDirs int
	var rootFiles, rootDirs int

	// First pass: collect all entries to determine the top-level prefix
	allEntries := make([]entryData, 0, len(zr.File))

	// Track explicit directory names to avoid double-counting
	explicitDirs := make(map[string]bool)

	for _, zf := range zr.File {
		if totalFiles >= maxEntries || totalDirs >= maxEntries {
			break
		}
		name := strings.TrimSuffix(zf.Name, "/")
		isDir := strings.HasSuffix(zf.Name, "/")
		modified := zf.Modified.Format("2006-01-02 15:04:05")

		if isDir {
			totalDirs++
			explicitDirs[name] = true
			allEntries = append(allEntries, entryData{name: name, isDir: true, modified: modified})
		} else {
			totalFiles++
			estimatedSize += int64(zf.UncompressedSize64)
			allEntries = append(allEntries, entryData{name: name, isDir: false, size: int64(zf.UncompressedSize64), modified: modified})
		}
	}

	// Determine if there are any root-level entries
	hasRootEntry := false
	for _, e := range allEntries {
		if filepath.Dir(e.name) == "." {
			hasRootEntry = true
			break
		}
	}

	// Collect ALL implied directories from nested paths (not just top-level)
	impliedDirs := make(map[string]bool)
	for _, e := range allEntries {
		if filepath.Dir(e.name) != "." {
			// This is a nested entry, extract all directory components
			dirPath := filepath.Dir(e.name)
			parts := strings.Split(dirPath, "/")
			var currentPath string
			for i, part := range parts {
				if i == 0 {
					currentPath = part
				} else {
					currentPath = currentPath + "/" + part
				}
				// Only add if not already an explicit directory
				if !explicitDirs[currentPath] {
					impliedDirs[currentPath] = true
				}
			}
		}
	}

	// Add implied directories to totalDirs (they are real directories in the archive)
	totalDirs += len(impliedDirs)

	// Find common prefix (used when no root entries)
	displayPrefix := ""
	if !hasRootEntry {
		displayPrefix = findDisplayPrefix(allEntries)
	}

	// Second pass: filter entries for display level (actual root-level entries)
	for _, e := range allEntries {
		isRootLevel := filepath.Dir(e.name) == "."

		if e.isDir {
			if isRootLevel {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: e.name, IsDir: true, Modified: e.modified})
			}
		} else {
			if isRootLevel {
				rootFiles++
				entries = append(entries, ArchiveEntry{Name: e.name, Size: e.size, IsDir: false, Modified: e.modified})
			}
		}
	}

	// Add implied directories (top-level directories that contain nested files)
	for impliedDir := range impliedDirs {
		// Only add to display if it's a top-level directory (no slash in path)
		if !strings.Contains(impliedDir, "/") {
			// Don't add if we already have this as an explicit root-level directory
			found := false
			for _, e := range entries {
				if e.Name == impliedDir && e.IsDir {
					found = true
					break
				}
			}
			if !found {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: impliedDir, IsDir: true, Modified: ""})
			}
		}
	}

	// If no root entries but we found a common prefix, add it as root-level entry
	if !hasRootEntry && displayPrefix != "" {
		topLevelDir := strings.TrimSuffix(displayPrefix, "/")
		found := false
		for _, e := range entries {
			if e.Name == topLevelDir && e.IsDir {
				found = true
				break
			}
		}
		if !found {
			rootDirs++
			entries = append(entries, ArchiveEntry{Name: topLevelDir, IsDir: true, Modified: ""})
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

	const maxEntries = 10000

	entries := make([]ArchiveEntry, 0)
	var estimatedSize int64
	var totalFiles, totalDirs int
	var rootFiles, rootDirs int

	// First pass: collect all entries to determine the top-level prefix
	allEntries := make([]entryData, 0)

	// Track explicit directory names to avoid double-counting
	explicitDirs := make(map[string]bool)

	for {
		if totalFiles >= maxEntries || totalDirs >= maxEntries {
			break
		}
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
			modified := hdr.ModTime.Format("2006-01-02 15:04:05")
			explicitDirs[name] = true
			allEntries = append(allEntries, entryData{name: name, isDir: true, modified: modified})
		case tar.TypeReg, tar.TypeRegA:
			totalFiles++
			estimatedSize += hdr.Size
			name := strings.TrimSuffix(hdr.Name, "/")
			modified := hdr.ModTime.Format("2006-01-02 15:04:05")
			allEntries = append(allEntries, entryData{name: name, isDir: false, size: hdr.Size, modified: modified})
		default:
			// Skip non-regular, non-directory entries
		}
	}

	// Determine if there are any root-level entries
	hasRootEntry := false
	for _, e := range allEntries {
		if filepath.Dir(e.name) == "." {
			hasRootEntry = true
			break
		}
	}

	// Collect ALL implied directories from nested paths (not just top-level)
	impliedDirs := make(map[string]bool)
	for _, e := range allEntries {
		if filepath.Dir(e.name) != "." {
			// This is a nested entry, extract all directory components
			dirPath := filepath.Dir(e.name)
			parts := strings.Split(dirPath, "/")
			var currentPath string
			for i, part := range parts {
				if i == 0 {
					currentPath = part
				} else {
					currentPath = currentPath + "/" + part
				}
				// Only add if not already an explicit directory
				if !explicitDirs[currentPath] {
					impliedDirs[currentPath] = true
				}
			}
		}
	}

	// Add implied directories to totalDirs (they are real directories in the archive)
	totalDirs += len(impliedDirs)

	// Find common prefix (used when no root entries)
	displayPrefix := ""
	if !hasRootEntry {
		displayPrefix = findDisplayPrefix(allEntries)
	}

	// Second pass: filter entries for display level (actual root-level entries)
	for _, e := range allEntries {
		isRootLevel := filepath.Dir(e.name) == "."

		if e.isDir {
			if isRootLevel {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: e.name, IsDir: true, Modified: e.modified})
			}
		} else {
			if isRootLevel {
				rootFiles++
				entries = append(entries, ArchiveEntry{Name: e.name, Size: e.size, IsDir: false, Modified: e.modified})
			}
		}
	}

	// Add implied directories (top-level directories that contain nested files)
	for impliedDir := range impliedDirs {
		// Only add to display if it's a top-level directory (no slash in path)
		if !strings.Contains(impliedDir, "/") {
			// Don't add if we already have this as an explicit root-level directory
			found := false
			for _, e := range entries {
				if e.Name == impliedDir && e.IsDir {
					found = true
					break
				}
			}
			if !found {
				rootDirs++
				entries = append(entries, ArchiveEntry{Name: impliedDir, IsDir: true, Modified: ""})
			}
		}
	}

	// If no root entries but we found a common prefix, add it as root-level entry
	if !hasRootEntry && displayPrefix != "" {
		topLevelDir := strings.TrimSuffix(displayPrefix, "/")
		found := false
		for _, e := range entries {
			if e.Name == topLevelDir && e.IsDir {
				found = true
				break
			}
		}
		if !found {
			rootDirs++
			entries = append(entries, ArchiveEntry{Name: topLevelDir, IsDir: true, Modified: ""})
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

// findDisplayPrefix finds the first-level directory that contains all entries.
// Returns the prefix with trailing slash (e.g., "pkg/"), or "" for root level.
func findDisplayPrefix(allEntries []entryData) string {
	if len(allEntries) == 0 {
		return ""
	}

	// Check if any entry is at root level
	hasRootEntry := false
	for _, e := range allEntries {
		if filepath.Dir(e.name) == "." {
			hasRootEntry = true
			break
		}
	}
	if hasRootEntry {
		return ""
	}

	// Find the first path component of the first entry
	firstEntry := allEntries[0].name
	firstSlash := strings.Index(firstEntry, "/")
	if firstSlash < 0 {
		return ""
	}
	firstComponent := firstEntry[:firstSlash]

	// Verify ALL entries share this first component
	for _, e := range allEntries[1:] {
		eFirstSlash := strings.Index(e.name, "/")
		if eFirstSlash < 0 {
			return ""
		}
		if e.name[:eFirstSlash] != firstComponent {
			return ""
		}
	}

	// Return the first component with trailing slash
	return firstComponent + "/"
}
