package main

import (
	"context"
	"encoding/json"
	"fmt"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/ops"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
	"filetoaster/internal/service"
	"filetoaster/internal/task"
)

// decompressTaskRequest is the subset of the decompress request the op needs
// to validate. Paths are typed references: a bare string (local) or
// {type, root, path} for an S3 root.
type decompressTaskRequest struct {
	Paths      []pathref.PathRef `json:"paths"`
	Into       string            `json:"into"`
	WindowPath string            `json:"windowPath"`
}

// decompressSpec is the resolved decompress plan: exactly one of Local or S3 is set.
type decompressSpec struct {
	Local *ops.DecompressPlan
	S3    *ops.S3DecompressPlan
}

func registerDecompressOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	rr := refResolver{local: roots, s3: s3roots}
	svc.Register(service.DecompressOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req decompressTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid decompress request: %w", err)
			}
			internals, err := rr.internals(req.Paths)
			if err != nil {
				return nil, nil, err
			}
			spec := &decompressSpec{}
			var meta []byte
			if hasAnyS3(req.Paths) {
				plan, err := ops.S3DecompressResolve(context.Background(), roots(), s3roots(), internals, req.Into)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(ops.DecompressMeta{
					Format:     plan.Format,
					Archive:    plan.Archive,
					ExtractDir: plan.ExtractDir,
					Into:       req.Into,
					WindowPath: req.WindowPath,
				})
				return spec, meta, nil
			}
			plan, err := ops.DecompressResolve(roots(), internals, req.Into)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(ops.DecompressMeta{
				Format:     plan.Format,
				Archive:    plan.Archive,
				ExtractDir: plan.ExtractDir,
				Into:       req.Into,
				WindowPath: req.WindowPath,
			})
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*decompressSpec)
			if s.S3 != nil {
				return ops.S3DecompressRun(ctx, s.S3, prog, &ops.S3CopyConfig{
					BufferSize: cfg.DecompressBufferSizeBytes(),
					TmpDir:     cfg.TMPDir,
				}, roots(), s3roots())
			}
			return ops.DecompressRun(ctx, s.Local, prog, &ops.DecompressConfig{BufferSize: cfg.DecompressBufferSizeBytes()})
		},
	})
}
