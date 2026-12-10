// S3-aware search operation: walks an S3 root prefix with ListObjectsV2 and
// applies the same client-side filters as the local search (name query, MIME
// types, extensions, size range, date bounds), streaming each match to the
// client as a "search-result" event and finishing with "search-complete".
package ops

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"strings"
	"time"

	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// S3SearchPlan is a validated, resolved search over an S3 root. It embeds
// SearchPlan so the shared filter matchers and meta serialization apply
// unchanged; RootPath holds the /s3/... virtual path of the search root.
type S3SearchPlan struct {
	SearchPlan
	Root string `json:"root"`
}

// S3SearchResolve validates the request, resolves the root against the S3
// roots (it must denote a directory), and normalizes the filters into a
// ready-to-execute plan.
func S3SearchResolve(ctx context.Context, s3Roots *s3fs.Roots, req SearchRequest) (*S3SearchPlan, error) {
	rawRoot := strings.TrimSpace(req.RootPath)
	if rawRoot == "" {
		return nil, SearchErrEmptyRoot
	}
	if !IsS3Path(rawRoot) {
		return nil, SearchErrEmptyRoot
	}
	if s3Roots == nil {
		return nil, s3fs.ErrOutsideRoots
	}
	query := strings.TrimSpace(req.Query)
	mimeTypes := normalizeList(req.MimeTypes)
	extensions := normalizeExtensions(req.Extensions)
	if query == "" && len(mimeTypes) == 0 && len(extensions) == 0 && req.MinSize <= 0 && req.MaxSize <= 0 &&
		strings.TrimSpace(req.CreatedAfter) == "" && strings.TrimSpace(req.CreatedBefore) == "" &&
		strings.TrimSpace(req.ModifiedAfter) == "" && strings.TrimSpace(req.ModifiedBefore) == "" {
		return nil, SearchErrEmptyCriteria
	}

	ref, err := resolveS3Path(ctx, s3Roots, rawRoot)
	if err != nil {
		return nil, err
	}
	if !ref.IsDir {
		return nil, SearchErrNotDirectory
	}

	plan := &S3SearchPlan{
		SearchPlan: SearchPlan{
			RootPath:   ref.Root.VirtualPath(ref.Key),
			Query:      query,
			MimeTypes:  mimeTypes,
			Extensions: extensions,
			MinSize:    maxInt64(req.MinSize, 0),
			MaxSize:    maxInt64(req.MaxSize, 0),
		},
		Root: ref.Root.Name,
	}
	if plan.MaxSize > 0 && plan.MinSize > plan.MaxSize {
		return nil, SearchErrInvalidSizeRange
	}
	var perr error
	if plan.CreatedAfter, perr = parseOptionalTime(req.CreatedAfter); perr != nil {
		return nil, perr
	}
	if plan.CreatedBefore, perr = parseOptionalTime(req.CreatedBefore); perr != nil {
		return nil, perr
	}
	if plan.ModifiedAfter, perr = parseOptionalTime(req.ModifiedAfter); perr != nil {
		return nil, perr
	}
	if plan.ModifiedBefore, perr = parseOptionalTime(req.ModifiedBefore); perr != nil {
		return nil, perr
	}
	return plan, nil
}

// S3SearchRun lists every object under the plan's root prefix and applies the
// filters with AND semantics, streaming matches as "search-result" events and
// finishing with "search-complete". Directories are synthesized from the
// objects' intermediate prefixes so name and date filters can match them the
// way the local search does. A cancelled context aborts and is returned.
func S3SearchRun(ctx context.Context, plan *S3SearchPlan, prog *task.Progression, s3Roots *s3fs.Roots) error {
	root, key, err := s3Roots.Resolve(plan.RootPath)
	if err != nil {
		return err
	}
	objs, err := root.ListAll(ctx, root.ListPrefix(key))
	if err != nil {
		return err
	}

	scanned := 0
	matches := 0
	prefix := root.ListPrefix(key)

	// Synthesize directory entries from intermediate prefixes.
	dirSeen := make(map[string]struct{})
	for _, o := range objs {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		rel := strings.TrimPrefix(o.Key, prefix)
		parts := strings.Split(strings.Trim(rel, "/"), "/")
		for i := 1; i < len(parts); i++ {
			dirSeen[strings.Join(parts[:i], "/")] = struct{}{}
		}
	}
	for dirRel := range dirSeen {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		scanned++
		name := path.Base(dirRel)
		info := s3FileInfo{name: name, isDir: true}
		if result, ok := plan.matchDir(root.VirtualPath(s3Join(key, dirRel)), name, info); ok {
			matches++
			updateMeta(&plan.SearchPlan, scanned, matches, prog)
			if data, err := json.Marshal(result); err == nil {
				prog.ReportEvent("search-result", data)
			}
		}
	}

	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		scanned++
		name := path.Base(o.Key)
		info := s3FileInfo{name: name, size: o.Size, mod: o.Modified}
		if result, ok := plan.matchFile(root.VirtualPath(o.Key), name, info); ok {
			matches++
			updateMeta(&plan.SearchPlan, scanned, matches, prog)
			if data, err := json.Marshal(result); err == nil {
				prog.ReportEvent("search-result", data)
			}
		}
		prog.AddFile()
	}

	if data, err := json.Marshal(map[string]int{"scanned": scanned, "matches": matches}); err == nil {
		prog.ReportEvent("search-complete", data)
	}
	return nil
}

// s3FileInfo adapts an S3 object's metadata to io/fs.FileInfo so the shared
// search matchers (which expect a FileInfo) work unchanged. S3 has no
// creation time, so searchTimes falls back to the modified time.
type s3FileInfo struct {
	name  string
	size  int64
	mod   time.Time
	isDir bool
}

func (i s3FileInfo) Name() string       { return i.name }
func (i s3FileInfo) Size() int64        { return i.size }
func (i s3FileInfo) Mode() os.FileMode  { return 0o444 }
func (i s3FileInfo) ModTime() time.Time { return i.mod }
func (i s3FileInfo) IsDir() bool        { return i.isDir }
func (i s3FileInfo) Sys() any           { return nil }
