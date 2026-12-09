package main

import (
	"context"
	"encoding/json"
	"fmt"

	"filetoaster/internal/fs"
	"filetoaster/internal/fs/ops"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
	"filetoaster/internal/service"
	"filetoaster/internal/task"
)

// deleteTaskRequest is the subset of the delete request the op needs to
// validate. Paths are typed references: a bare string (local) or
// {type, root, path} for an S3 root.
type deleteTaskRequest struct {
	Paths []pathref.PathRef `json:"paths"`
}

// deleteSpec is the resolved delete plan: exactly one of Local or S3 is set.
type deleteSpec struct {
	Local *ops.DeletePlan
	S3    *ops.S3DeletePlan
}

// registerDeleteOp wires the delete operation into the task service. The roots
// factories are captured so validation stays confined to the allowed folders
// and the configured S3 roots, and the runner closes over the resolved plan.
// Adding a new operation follows the same shape: implement the work and
// Register it.
func registerDeleteOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots) {
	rr := refResolver{local: roots, s3: s3roots}
	svc.Register(service.DeleteOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req deleteTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid delete request: %w", err)
			}
			if len(req.Paths) == 0 {
				return nil, nil, fmt.Errorf("invalid delete request: paths are required")
			}
			internals, err := rr.internals(req.Paths)
			if err != nil {
				return nil, nil, err
			}
			spec := &deleteSpec{}
			var meta []byte
			if hasAnyS3(req.Paths) {
				plan, err := ops.S3DeleteResolve(context.Background(), roots(), s3roots(), internals)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(plan)
				return spec, meta, nil
			}
			plan, err := ops.DeleteResolve(roots(), internals)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(plan)
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*deleteSpec)
			if s.S3 != nil {
				return ops.S3DeleteRun(ctx, s.S3, prog, s3roots())
			}
			return ops.DeleteRun(ctx, s.Local, prog)
		},
	})
}
