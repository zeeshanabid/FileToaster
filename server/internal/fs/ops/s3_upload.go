// S3-aware upload finalize: moves a completed chunked-upload staging tree
// (already assembled under tmp_dir by the upload session) into an S3 root.
// Each staged file is streamed to its destination object key with the same
// " (copy)" collision convention as the local finalize, empty directories
// become zero-byte markers, and the staging tree is removed only after every
// file has been stored so a failure can be retried (the age sweep later
// reclaims orphaned staging).
package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/task"
)

// S3UploadPlan is a validated, resolved staging→S3 finalize ready to run.
type S3UploadPlan struct {
	// Staging is the local staging directory holding the uploaded tree.
	Staging string `json:"staging"`
	// Dest is the resolved /s3/... virtual path of the destination directory.
	Dest string `json:"dest"`
	// Files is the number of staged files (task label).
	Files int `json:"files"`
}

// S3UploadResolve validates the finalize request: the staging directory must
// exist and the destination must resolve to an S3 root directory (an existing
// file destination is rejected).
func S3UploadResolve(ctx context.Context, s3Roots *s3fs.Roots, staging, dest string) (*S3UploadPlan, error) {
	if strings.TrimSpace(staging) == "" || strings.TrimSpace(dest) == "" {
		return nil, errors.New("upload finalize requires 'staging' and 'dest'")
	}
	if s3Roots == nil {
		return nil, s3fs.ErrOutsideRoots
	}
	if !IsS3Path(dest) {
		return nil, fmt.Errorf("s3 upload finalize destination %q is not an s3 path", dest)
	}
	info, err := os.Stat(staging)
	if err != nil {
		return nil, fmt.Errorf("staging directory %q is not accessible: %w", staging, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("staging %q is not a directory", staging)
	}
	ref, err := resolveS3Path(ctx, s3Roots, dest)
	if err != nil {
		if errors.Is(err, s3fs.ErrNotFound) {
			// Missing destination directory: allowed, it is created implicitly.
			root, key, rerr := s3Roots.Resolve(dest)
			if rerr != nil {
				return nil, rerr
			}
			ref = s3Ref{Root: root, Key: key, IsDir: true}
		} else {
			return nil, err
		}
	}
	if !ref.IsDir {
		return nil, ErrDestIsFile
	}
	files := 0
	err = filepath.WalkDir(staging, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &S3UploadPlan{Staging: staging, Dest: dest, Files: files}, nil
}

// S3UploadRun streams every staged file into the destination S3 directory,
// reporting progress through prog. Colliding keys are renamed with the " (copy)"
// convention so nothing is clobbered. On success the staging tree is removed;
// on failure it is kept so the finalize can be retried.
func S3UploadRun(ctx context.Context, plan *S3UploadPlan, prog *task.Progression, cfg *S3CopyConfig, s3Roots *s3fs.Roots) error {
	if s3Roots == nil {
		return s3fs.ErrOutsideRoots
	}
	root, destKey, err := s3Roots.Resolve(plan.Dest)
	if err != nil {
		return err
	}

	var files []string
	var emptyDirs []string
	err = filepath.WalkDir(plan.Staging, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(plan.Staging, p)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			entries, rerr := os.ReadDir(p)
			if rerr != nil {
				return rerr
			}
			if len(entries) == 0 {
				emptyDirs = append(emptyDirs, rel)
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return err
	}

	var totalBytes int64
	for _, rel := range files {
		info, err := os.Stat(filepath.Join(plan.Staging, rel))
		if err != nil {
			return err
		}
		totalBytes += info.Size()
	}
	prog.SetTotal(totalBytes, len(files))

	for _, rel := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		src := filepath.Join(plan.Staging, rel)
		key := s3Join(destKey, filepath.ToSlash(rel))
		key, err = s3UniqueKey(ctx, root, key)
		if err != nil {
			return err
		}
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		if err := root.Upload(ctx, key, f, -1, prog.AddBytes); err != nil {
			f.Close()
			return err
		}
		f.Close()
		prog.AddFile()
	}

	// Recreate empty directories as zero-byte markers.
	for _, rel := range emptyDirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		key := s3Join(destKey, filepath.ToSlash(rel)) + "/"
		_, err := root.Client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(root.Bucket),
			Key:           aws.String(key),
			Body:          strings.NewReader(""),
			ContentLength: aws.Int64(0),
		})
		if err != nil {
			return err
		}
	}

	// Consume the staging tree only after everything is stored.
	return os.RemoveAll(plan.Staging)
}
