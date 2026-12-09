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

// moveTaskRequest is the subset of the move request the op needs to validate.
// Paths and Dest are typed references: a bare string (local) or
// {type, root, path} for an S3 root.
type moveTaskRequest struct {
	Paths []pathref.PathRef `json:"paths"`
	Dest  pathref.PathRef   `json:"dest"`
}

// moveSpec is the resolved move plan: exactly one of Local or S3 is set.
type moveSpec struct {
	Local *ops.MovePlan
	S3    *ops.S3MovePlan
}

// registerMoveOp wires the move operation into the task service. The roots
// factories are captured so validation stays confined to the allowed folders
// and the configured S3 roots, and the runner closes over the resolved plan.
// Move overwrites an existing same-name item at the destination, so (unlike
// copy) there is no conflict field here.
func registerMoveOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	rr := refResolver{local: roots, s3: s3roots}
	svc.Register(service.MoveOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req moveTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid move request: %w", err)
			}
			if len(req.Paths) == 0 || !req.Dest.Valid() {
				return nil, nil, fmt.Errorf("invalid move request: paths and dest are required")
			}
			internals, err := rr.internals(req.Paths)
			if err != nil {
				return nil, nil, err
			}
			destInternal, err := rr.internal(req.Dest)
			if err != nil {
				return nil, nil, err
			}
			spec := &moveSpec{}
			var meta []byte
			if hasAnyS3(req.Paths) || req.Dest.IsS3() {
				plan, err := ops.S3MoveResolve(context.Background(), roots(), s3roots(), internals, destInternal)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(plan)
				return spec, meta, nil
			}
			plan, err := ops.MoveResolve(roots(), internals, destInternal)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(plan)
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*moveSpec)
			if s.S3 != nil {
				return ops.S3MoveRun(ctx, s.S3, prog, &ops.S3CopyConfig{
					BufferSize: cfg.MoveBufferSizeBytes(),
					TmpDir:     cfg.TMPDir,
				}, roots(), s3roots())
			}
			return ops.MoveRun(ctx, s.Local, prog, &ops.MoveConfig{BufferSize: cfg.MoveBufferSizeBytes()})
		},
	})
}
