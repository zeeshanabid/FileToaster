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

// compressTaskRequest is the subset of the compress request the op needs to
// validate. Paths are typed references: a bare string (local) or
// {type, root, path} for an S3 root.
type compressTaskRequest struct {
	Paths            []pathref.PathRef `json:"paths"`
	Format           string            `json:"format"`
	CompressionLevel int               `json:"compressionLevel"`
}

// compressSpec is the resolved compress plan: exactly one of Local or S3 is set.
type compressSpec struct {
	Local *ops.CompressPlan
	S3    *ops.S3CompressPlan
}

func registerCompressOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	rr := refResolver{local: roots, s3: s3roots}
	svc.Register(service.CompressOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req compressTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid compress request: %w", err)
			}
			internals, err := rr.internals(req.Paths)
			if err != nil {
				return nil, nil, err
			}
			spec := &compressSpec{}
			var meta []byte
			if hasAnyS3(req.Paths) {
				plan, err := ops.S3CompressResolve(context.Background(), roots(), s3roots(), internals, req.Format, req.CompressionLevel)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(ops.CompressMeta{
					Format: plan.Format,
					Dest:   plan.Dest,
					Source: len(plan.Sources),
				})
				return spec, meta, nil
			}
			plan, err := ops.CompressResolve(roots(), internals, req.Format, req.CompressionLevel)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(ops.CompressMeta{
				Format: plan.Format,
				Dest:   plan.Dest,
				Source: len(plan.Sources),
			})
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*compressSpec)
			if s.S3 != nil {
				return ops.S3CompressRun(ctx, s.S3, prog, &ops.S3CopyConfig{
					BufferSize: cfg.CompressBufferSizeBytes(),
					TmpDir:     cfg.TMPDir,
				}, roots(), s3roots())
			}
			plan := s.Local
			return ops.CompressRun(ctx, plan, prog, &ops.CompressConfig{
				BufferSize:       cfg.CompressBufferSizeBytes(),
				CompressionLevel: plan.CompressionLevel,
			})
		},
	})
}
