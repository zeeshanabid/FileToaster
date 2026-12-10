package s3fs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Transfer tuning. multipartThreshold is the object size at which Upload
// switches from a single PutObject to a multipart upload; partSize is the
// multipart chunk size (S3 requires parts of at least 5 MiB except the last).
// deleteBatchMax is the S3 DeleteObjects per-request key limit.
const (
	multipartThreshold = 64 << 20 // 64 MiB
	partSize           = 16 << 20 // 16 MiB
	deleteBatchMax     = 1000
)

// Object is one bucket object as reported by ListAll: its key, byte size, and
// last-modified time.
type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

// ListAll recursively lists every object under prefix (paginated), returning
// key, size, and modified time. Directory-marker objects (keys ending in "/")
// are included so callers can recreate empty directories; filtering them is
// the caller's choice.
func (root *Root) ListAll(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	var token *string
	for {
		resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(root.Bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, err
		}
		for _, obj := range resp.Contents {
			if obj.Key == nil {
				continue
			}
			o := Object{Key: *obj.Key}
			if obj.Size != nil {
				o.Size = *obj.Size
			}
			if obj.LastModified != nil {
				o.Modified = *obj.LastModified
			}
			out = append(out, o)
		}
		if resp.IsTruncated == nil || !*resp.IsTruncated {
			return out, nil
		}
		token = resp.NextContinuationToken
	}
}

// Download streams the object at key into w, reporting each transferred chunk
// through onBytes (may be nil). The object body is always closed.
func (root *Root) Download(ctx context.Context, key string, w io.Writer, onBytes func(int64)) error {
	resp, err := root.Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	buf := make([]byte, partSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return nil
			}
			return rerr
		}
	}
}

// Upload writes r to key. Objects at or above multipartThreshold use a
// multipart upload (CreateMultipartUpload → UploadPart → Complete); smaller
// objects use a single PutObject. size may be -1 when unknown, in which case
// the upload buffers through a single PutObject when the stream stays small.
// onBytes, if non-nil, receives each chunk transferred. On any failure the
// multipart upload is aborted so no parts are left billing.
func (root *Root) Upload(ctx context.Context, key string, r io.Reader, size int64, onBytes func(int64)) error {
	if size >= multipartThreshold {
		return root.uploadMultipart(ctx, key, r, onBytes)
	}
	if size >= 0 {
		body := io.Reader(r)
		contentLength := size
		if onBytes != nil {
			// The SDK signs the request by computing the payload SHA-256 over
			// the whole body and then rewinds it before sending, so the body it
			// is handed must be seekable. A progress-counting wrapper is not,
			// so buffer the body (PutObject is only used below the multipart
			// threshold) and count progress while reading into the buffer —
			// the same approach the unknown-size path below uses. This keeps
			// progress accurate (counted once, during the buffered read) and
			// the body seekable for the SDK's rewind.
			buf := make([]byte, 0, size)
			tmp := make([]byte, 32*1024)
			for {
				n, rerr := r.Read(tmp)
				if n > 0 {
					buf = append(buf, tmp[:n]...)
					onBytes(int64(n))
				}
				if rerr != nil {
					if errors.Is(rerr, io.EOF) {
						break
					}
					return rerr
				}
			}
			body = bytes.NewReader(buf)
			contentLength = int64(len(buf))
		}
		_, err := root.Client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(root.Bucket),
			Key:           aws.String(key),
			Body:          body,
			ContentLength: aws.Int64(contentLength),
		})
		return err
	}
	// Unknown size: buffer up to the threshold, then decide.
	buf := make([]byte, multipartThreshold+1)
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	buf = buf[:n]
	if int64(n) > multipartThreshold {
		// Exceeded the threshold while buffering: multipart the buffered
		// prefix followed by the rest of the stream.
		return root.uploadMultipart(ctx, key, io.MultiReader(bytes.NewReader(buf), r), onBytes)
	}
	if onBytes != nil && n > 0 {
		onBytes(int64(n))
	}
	_, err = root.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(root.Bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(buf),
		ContentLength: aws.Int64(int64(n)),
	})
	return err
}

// uploadMultipart performs a chunked multipart upload from r.
func (root *Root) uploadMultipart(ctx context.Context, key string, r io.Reader, onBytes func(int64)) error {
	created, err := root.Client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return err
	}
	uploadID := aws.ToString(created.UploadId)

	abort := func() {
		_, _ = root.Client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(root.Bucket),
			Key:      aws.String(key),
			UploadId: aws.String(uploadID),
		})
	}

	part := make([]byte, partSize)
	var completed []s3types.CompletedPart
	for number := int32(1); ; number++ {
		if err := ctx.Err(); err != nil {
			abort()
			return err
		}
		n, rerr := io.ReadFull(r, part)
		if n > 0 {
			resp, perr := root.Client.UploadPart(ctx, &s3.UploadPartInput{
				Bucket:        aws.String(root.Bucket),
				Key:           aws.String(key),
				UploadId:      aws.String(uploadID),
				PartNumber:    aws.Int32(number),
				Body:          bytes.NewReader(part[:n]),
				ContentLength: aws.Int64(int64(n)),
			})
			if perr != nil {
				abort()
				return perr
			}
			completed = append(completed, s3types.CompletedPart{
				ETag:       resp.ETag,
				PartNumber: aws.Int32(number),
			})
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
				break
			}
			abort()
			return rerr
		}
	}
	if len(completed) == 0 {
		// Multipart requires at least one part; an empty stream is a plain
		// zero-byte object.
		abort()
		_, err = root.Client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(root.Bucket),
			Key:           aws.String(key),
			Body:          bytes.NewReader(nil),
			ContentLength: aws.Int64(0),
		})
		return err
	}
	_, err = root.Client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(root.Bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
		MultipartUpload: &s3types.CompletedMultipartUpload{
			Parts: completed,
		},
	})
	if err != nil {
		abort()
	}
	return err
}

// CopyObjectBetween performs a server-side copy of an object between S3 keys
// (same bucket, same endpoint). For objects below multipartThreshold it uses a
// single CopyObject call. For larger objects it uses UploadPartCopy to perform
// the copy in chunks, reporting progress through onBytes after each part
// completes. The source root provides the client and the source key; the
// destination root provides the destination bucket and key.
func CopyObjectBetween(ctx context.Context, srcRoot, dstRoot *Root, srcKey, dstKey string, size int64, onBytes func(int64)) error {
	if size < multipartThreshold {
		_, err := srcRoot.Client.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket:     aws.String(dstRoot.Bucket),
			CopySource: aws.String(srcRoot.Bucket + "/" + srcKey),
			Key:        aws.String(dstKey),
		})
		return err
	}

	created, err := srcRoot.Client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(dstRoot.Bucket),
		Key:    aws.String(dstKey),
	})
	if err != nil {
		return err
	}
	uploadID := aws.ToString(created.UploadId)

	abort := func() {
		_, _ = srcRoot.Client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(dstRoot.Bucket),
			Key:      aws.String(dstKey),
			UploadId: aws.String(uploadID),
		})
	}

	var completed []s3types.CompletedPart
	for offset, number := int64(0), int32(1); offset < size; offset += partSize {
		if err := ctx.Err(); err != nil {
			abort()
			return err
		}
		end := min(offset+partSize, size)
		rangeStr := fmt.Sprintf("bytes=%d-%d", offset, end-1)
		resp, err := srcRoot.Client.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
			Bucket:          aws.String(dstRoot.Bucket),
			CopySource:      aws.String(srcRoot.Bucket + "/" + srcKey),
			Key:             aws.String(dstKey),
			UploadId:        aws.String(uploadID),
			PartNumber:      aws.Int32(number),
			CopySourceRange: aws.String(rangeStr),
		})
		if err != nil {
			abort()
			return err
		}
		completed = append(completed, s3types.CompletedPart{
			ETag:       resp.CopyPartResult.ETag,
			PartNumber: aws.Int32(number),
		})
		if onBytes != nil {
			onBytes(end - offset)
		}
		number++
	}

	_, err = srcRoot.Client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(dstRoot.Bucket),
		Key:      aws.String(dstKey),
		UploadId: aws.String(uploadID),
		MultipartUpload: &s3types.CompletedMultipartUpload{
			Parts: completed,
		},
	})
	if err != nil {
		abort()
	}
	return err
}

// DeleteKeys removes the given object keys in DeleteObjects batches of up to
// deleteBatchMax. Per-object errors reported by the service are aggregated
// into a single error; a failed batch does not stop the remaining batches.
func (root *Root) DeleteKeys(ctx context.Context, keys []string) error {
	var errs []error
	for start := 0; start < len(keys); start += deleteBatchMax {
		end := min(start+deleteBatchMax, len(keys))
		batch := make([]s3types.ObjectIdentifier, 0, end-start)
		for _, k := range keys[start:end] {
			batch = append(batch, s3types.ObjectIdentifier{Key: aws.String(k)})
		}
		resp, err := root.Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(root.Bucket),
			Delete: &s3types.Delete{Objects: batch},
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range resp.Errors {
			errs = append(errs, fmt.Errorf("%s: %s", aws.ToString(e.Key), aws.ToString(e.Message)))
		}
	}
	return errors.Join(errs...)
}

// HasChildren reports whether any object exists under key treated as a
// directory (prefix key + "/"), using a single capped listing. It is how an
// S3 "directory" without a marker object is detected.
func (root *Root) HasChildren(ctx context.Context, key string) (bool, error) {
	resp, err := root.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(root.Bucket),
		Prefix:  aws.String(root.ListPrefix(key)),
		MaxKeys: aws.Int32(1),
	})
	if err != nil {
		return false, err
	}
	return len(resp.Contents) > 0 || len(resp.CommonPrefixes) > 0, nil
}

// Exists reports whether an object exists at key. Service errors other than
// "not found" are returned as errors.
func (root *Root) Exists(ctx context.Context, key string) (bool, error) {
	_, err := root.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
	})
	switch {
	case err == nil:
		return true, nil
	case isNotFound(err):
		return false, nil
	default:
		return false, err
	}
}

// HeadSize returns the byte size of the object at key, or -1 with a nil error
// when the object does not exist. Other errors are returned as-is.
func (root *Root) HeadSize(ctx context.Context, key string) (int64, error) {
	resp, err := root.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(root.Bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isNotFound(err) {
			return -1, nil
		}
		return 0, err
	}
	if resp.ContentLength == nil {
		return 0, nil
	}
	return *resp.ContentLength, nil
}
