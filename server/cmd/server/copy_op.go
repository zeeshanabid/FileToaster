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

// copyTaskRequest is the subset of the copy request the op needs to validate.
// Paths and Dest are typed references: a bare string (local) or
// {type, root, path} for an S3 root.
type copyTaskRequest struct {
	Paths []pathref.PathRef `json:"paths"`
	Dest  pathref.PathRef   `json:"dest"`
}

// copySpec is the resolved copy plan: exactly one of Local or S3 is set,
// depending on whether the request touched an S3 root.
type copySpec struct {
	Local *ops.Plan
	S3    *ops.S3CopyPlan
}

// registerCopyOp wires the copy operation into the task service. The roots
// factories are captured so validation stays confined to the allowed folders
// and the configured S3 roots; the runner closes over the resolved plan.
// Destination collisions are resolved server-side by renaming (see
// ops.Resolve / ops.S3CopyResolve), so no overwrite prompt or 409 is produced.
func registerCopyOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	rr := refResolver{local: roots, s3: s3roots}
	svc.Register(service.CopyOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req copyTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid copy request: %w", err)
			}
			if len(req.Paths) == 0 || !req.Dest.Valid() {
				return nil, nil, fmt.Errorf("invalid copy request: paths and dest are required")
			}
			internals, err := rr.internals(req.Paths)
			if err != nil {
				return nil, nil, err
			}
			destInternal, err := rr.internal(req.Dest)
			if err != nil {
				return nil, nil, err
			}
			spec := &copySpec{}
			var meta []byte
			if hasAnyS3(req.Paths) || req.Dest.IsS3() {
				plan, err := ops.S3CopyResolve(context.Background(), roots(), s3roots(), internals, destInternal)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(plan)
				return spec, meta, nil
			}
			plan, err := ops.Resolve(roots(), internals, destInternal)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(plan)
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*copySpec)
			if s.S3 != nil {
				return ops.S3CopyRun(ctx, s.S3, prog, &ops.S3CopyConfig{
					BufferSize: cfg.CopyBufferSizeBytes(),
					TmpDir:     cfg.TMPDir,
				}, roots(), s3roots())
			}
			return ops.Run(ctx, s.Local, prog, &ops.CopyConfig{BufferSize: cfg.CopyBufferSizeBytes()})
		},
	})
}
