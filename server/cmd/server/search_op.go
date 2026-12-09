package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"filetoaster/internal/config"
	"filetoaster/internal/fs"
	"filetoaster/internal/fs/ops"
	"filetoaster/internal/fs/s3fs"
	"filetoaster/internal/pathref"
	"filetoaster/internal/service"
	"filetoaster/internal/task"
)

// searchTaskRequest is the search request with a typed root: the client sends
// either the legacy "rootPath" string (local) or a typed "root" reference
// ({type, root, path}). Embedded ops.SearchRequest fields are promoted, so
// the filter fields keep their original JSON names.
type searchTaskRequest struct {
	Root pathref.PathRef `json:"root"`
	ops.SearchRequest
}

// searchSpec is the resolved search plan: exactly one of Local or S3 is set.
type searchSpec struct {
	Local *ops.SearchPlan
	S3    *ops.S3SearchPlan
}

// registerSearchOp wires the recursive search operation into the task service.
// The roots factories are captured so the requested search folder stays
// confined to the allowed folders and the configured S3 roots, and the runner
// closes over the resolved plan. Search reuses the task engine (worker pool,
// cancellation, SSE progress) and additionally streams each match over SSE as
// a "search-result" event.
func registerSearchOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	svc.Register(service.SearchOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req searchTaskRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid search request: %w", err)
			}
			// A typed root reference overrides the legacy rootPath string.
			if strings.TrimSpace(req.Root.Path) != "" {
				req.SearchRequest.RootPath = req.Root.Path
			}
			spec := &searchSpec{}
			var meta []byte
			if req.Root.IsS3() {
				req.SearchRequest.RootPath = req.Root.Virtual()
				plan, err := ops.S3SearchResolve(context.Background(), s3roots(), req.SearchRequest)
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta, _ = json.Marshal(plan)
				return spec, meta, nil
			}
			plan, err := ops.SearchResolve(roots(), req.SearchRequest)
			if err != nil {
				return nil, nil, err
			}
			spec.Local = plan
			meta, _ = json.Marshal(plan)
			return spec, meta, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*searchSpec)
			if s.S3 != nil {
				return ops.S3SearchRun(ctx, s.S3, prog, s3roots())
			}
			return ops.SearchRun(ctx, s.Local, prog, cfg.SearchParallelWorkers)
		},
	})
}
