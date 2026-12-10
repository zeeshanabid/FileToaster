package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"filetoaster/internal/config"
	"filetoaster/internal/fs/s3fs"
)

// apiFakeS3 is a minimal in-memory S3API for the fs API routing tests.
type apiFakeS3 struct {
	objects map[string][]byte
}

func (f *apiFakeS3) ListObjectsV2(_ context.Context, params *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	prefix := aws.ToString(params.Prefix)
	delimiter := aws.ToString(params.Delimiter)
	out := &s3.ListObjectsV2Output{IsTruncated: aws.Bool(false)}
	seen := map[string]struct{}{}
	for key, data := range f.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(key, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				cp := prefix + rest[:i+len(delimiter)]
				if _, dup := seen[cp]; !dup {
					seen[cp] = struct{}{}
					out.CommonPrefixes = append(out.CommonPrefixes, s3types.CommonPrefix{Prefix: aws.String(cp)})
				}
				continue
			}
		}
		out.Contents = append(out.Contents, s3types.Object{Key: aws.String(key), Size: aws.Int64(int64(len(data)))})
	}
	return out, nil
}

func (f *apiFakeS3) HeadObject(_ context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	data, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(data)))}, nil
}

func (f *apiFakeS3) GetObject(_ context.Context, params *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	data, ok := f.objects[aws.ToString(params.Key)]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("not found")}
	}
	// Honor a single byte range like the real service: slice the object and
	// report the range metadata. An unsatisfiable range is an error (the real
	// service answers 416 InvalidRange); the handler pre-validates ranges, so
	// this branch only guards against misuse.
	if rng, unsatisfiable := parseByteRange(aws.ToString(params.Range), int64(len(data))); rng != nil || unsatisfiable {
		if unsatisfiable {
			return nil, errors.New("InvalidRange: range not satisfiable")
		}
		out := &s3.GetObjectOutput{
			Body:          io.NopCloser(bytes.NewReader(data[rng.start : rng.end+1])),
			ContentLength: aws.Int64(rng.end - rng.start + 1),
			ContentRange:  aws.String(fmt.Sprintf("bytes %d-%d/%d", rng.start, rng.end, len(data))),
		}
		return out, nil
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func (f *apiFakeS3) PutObject(_ context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	var data []byte
	if params.Body != nil {
		b, err := io.ReadAll(params.Body)
		if err != nil {
			return nil, err
		}
		data = b
	}
	f.objects[aws.ToString(params.Key)] = data
	return &s3.PutObjectOutput{}, nil
}

func (f *apiFakeS3) CopyObject(_ context.Context, params *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	src := aws.ToString(params.CopySource)
	if i := strings.Index(src, "/"); i >= 0 {
		src = src[i+1:]
	}
	data, ok := f.objects[src]
	if !ok {
		return nil, &s3types.NotFound{Message: aws.String("source not found")}
	}
	f.objects[aws.ToString(params.Key)] = data
	return &s3.CopyObjectOutput{}, nil
}

func (f *apiFakeS3) UploadPartCopy(_ context.Context, _ *s3.UploadPartCopyInput, _ ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error) {
	return nil, errors.New("not used")
}

func (f *apiFakeS3) DeleteObject(_ context.Context, params *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	delete(f.objects, aws.ToString(params.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func (f *apiFakeS3) DeleteObjects(_ context.Context, params *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	if params.Delete != nil {
		for _, o := range params.Delete.Objects {
			delete(f.objects, aws.ToString(o.Key))
		}
	}
	return &s3.DeleteObjectsOutput{}, nil
}

func (f *apiFakeS3) CreateMultipartUpload(_ context.Context, _ *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	return nil, errors.New("not used")
}

func (f *apiFakeS3) UploadPart(_ context.Context, _ *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	return nil, errors.New("not used")
}

func (f *apiFakeS3) CompleteMultipartUpload(_ context.Context, _ *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	return nil, errors.New("not used")
}

func (f *apiFakeS3) AbortMultipartUpload(_ context.Context, _ *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	return nil, errors.New("not used")
}

// s3TestConfig builds an fsConfig with a local root and one fake-backed S3
// root holding a few objects.
func s3TestConfig(t *testing.T) (fsConfig, *apiFakeS3) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := &apiFakeS3{objects: map[string][]byte{
		"dir/a.txt":     []byte("s3-a"),
		"dir/sub/c.txt": []byte("s3-c"),
		"other.txt":     []byte("other"),
	}}
	s3Roots, err := s3fs.NewRootsWithClients(
		[]config.S3CompatibleRoot{{Name: "mybucket", Bucket: "bucket", AccessKey: "k", SecretKey: "s"}},
		map[string]s3fs.S3API{"mybucket": fake},
	)
	if err != nil {
		t.Fatal(err)
	}
	cfg := fsConfig{
		AllowedPaths:      []config.AllowedPath{{Name: "Files", Path: root}},
		S3CompatibleRoots: []config.S3CompatibleRoot{{Name: "mybucket", Bucket: "bucket"}},
		S3:                s3Roots,
	}
	return cfg, fake
}

func TestServeRootsIncludesS3Roots(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveRoots(rec, httptest.NewRequest(http.MethodPost, "/api/fs/roots", nil), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		AllowedPaths []map[string]string `json:"allowed_paths"`
		S3Roots      []map[string]string `json:"s3_roots"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.S3Roots) != 1 || body.S3Roots[0]["name"] != "mybucket" || body.S3Roots[0]["bucket"] != "bucket" {
		t.Errorf("s3_roots = %v", body.S3Roots)
	}
	if len(body.AllowedPaths) != 1 {
		t.Errorf("allowed_paths = %v", body.AllowedPaths)
	}
}

func TestServeFsListS3Typed(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveFsList(rec, httptest.NewRequest(http.MethodPost, "/api/fs",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"mybucket","path":"dir"}}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Path    string `json:"path"`
		Entries []struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Path     string `json:"path"`
			RootType string `json:"rootType"`
			Root     string `json:"root"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Path != "dir" {
		t.Errorf("path echo = %q", body.Path)
	}
	got := map[string]string{}
	for _, e := range body.Entries {
		if e.RootType != "s3" || e.Root != "mybucket" {
			t.Errorf("entry %q not typed: %+v", e.Name, e)
		}
		got[e.Name] = e.Type
		if strings.HasPrefix(e.Path, "/__s3__/") {
			t.Errorf("entry path leaks virtual identifier: %q", e.Path)
		}
	}
	if got["a.txt"] != "file" || got["sub"] != "dir" {
		t.Errorf("entries = %v", got)
	}
}

func TestServeFsListS3RootItself(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	// An S3 reference with an empty path denotes the root itself and must list.
	serveFsList(rec, httptest.NewRequest(http.MethodPost, "/api/fs",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"mybucket","path":""}}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	// The fake holds dir/, dir/sub/, other.txt; the root listing shows dir + other.txt.
	names := map[string]bool{}
	for _, e := range body.Entries {
		names[e.Name] = true
	}
	if !names["dir"] || !names["other.txt"] {
		t.Errorf("root listing = %v", names)
	}
}

func TestServeFsListUnknownS3Root(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveFsList(rec, httptest.NewRequest(http.MethodPost, "/api/fs",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"nope","path":"x"}}`))), cfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for unknown root", rec.Code)
	}
}

func TestServeFsListLegacyStringIsLocal(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveFsList(rec, httptest.NewRequest(http.MethodPost, "/api/fs",
		bytes.NewReader([]byte(`{"path":"`+filepath.Join(cfg.AllowedPaths[0].Path, "")+`"}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestServeFsMkdirS3(t *testing.T) {
	cfg, fake := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveFsMkdir(rec, httptest.NewRequest(http.MethodPost, "/api/fs/mkdir",
		bytes.NewReader([]byte(`{"parent":{"type":"s3","root":"mybucket","path":"dir"},"name":"newdir"}`))), cfg)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok := fake.objects["dir/newdir/"]; !ok {
		t.Errorf("marker missing: %v", keys(fake.objects))
	}
}

func TestServeFsRenameMixedRejected(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	body := []byte(`{"paths":[{"type":"local","path":"` + filepath.Join(cfg.AllowedPaths[0].Path, "a.txt") + `"},{"type":"s3","root":"mybucket","path":"other.txt"}],"name":"x"}`)
	serveFsRename(rec, httptest.NewRequest(http.MethodPost, "/api/fs/rename", bytes.NewReader(body)), cfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for mixed kinds", rec.Code)
	}
}

func TestServeFsRenameS3(t *testing.T) {
	cfg, fake := s3TestConfig(t)
	rec := httptest.NewRecorder()
	body := []byte(`{"paths":[{"type":"s3","root":"mybucket","path":"other.txt"}],"name":"renamed.txt"}`)
	serveFsRename(rec, httptest.NewRequest(http.MethodPost, "/api/fs/rename", bytes.NewReader(body)), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok := fake.objects["renamed.txt"]; !ok {
		t.Errorf("rename did not apply: %v", keys(fake.objects))
	}
}

func TestServeFsInfoS3(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	body := []byte(`{"paths":[{"type":"s3","root":"mybucket","path":"dir/a.txt"}]}`)
	serveFsInfo(rec, httptest.NewRequest(http.MethodPost, "/api/fs/info", bytes.NewReader(body)), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out struct {
		Items []struct {
			Path     string `json:"path"`
			RootType string `json:"rootType"`
			Root     string `json:"root"`
			Type     string `json:"type"`
		} `json:"items"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 {
		t.Fatalf("items = %d", len(out.Items))
	}
	if out.Items[0].Path != "dir/a.txt" || out.Items[0].RootType != "s3" || out.Items[0].Root != "mybucket" {
		t.Errorf("item = %+v", out.Items[0])
	}
}

func TestServeFsValidatePathS3(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	serveFsValidatePath(rec, httptest.NewRequest(http.MethodPost, "/api/fs/validate-path",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"mybucket","path":"dir"}}`))), cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	serveFsValidatePath(rec, httptest.NewRequest(http.MethodPost, "/api/fs/validate-path",
		bytes.NewReader([]byte(`{"path":{"type":"s3","root":"mybucket","path":"missing"}}`))), cfg)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for missing s3 dir", rec.Code)
	}
}

func TestServeFsSaveRejectsS3(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	body := []byte(`{"path":{"type":"s3","root":"mybucket","path":"dir/a.txt"},"content":"x"}`)
	serveFsSave(rec, httptest.NewRequest(http.MethodPost, "/api/fs/save", bytes.NewReader(body)), cfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for s3 save", rec.Code)
	}
}

func TestServeFsArchiveInfoRejectsS3(t *testing.T) {
	cfg, _ := s3TestConfig(t)
	rec := httptest.NewRecorder()
	body := []byte(`{"path":{"type":"s3","root":"mybucket","path":"dir/a.txt"}}`)
	serveFsArchiveInfo(rec, httptest.NewRequest(http.MethodPost, "/api/fs/archive-info", bytes.NewReader(body)), cfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for s3 archive info", rec.Code)
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
