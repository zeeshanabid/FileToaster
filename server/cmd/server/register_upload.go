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
	"filetoaster/internal/upload"
)

// finalizeUploadRequest is the body that creates the tracked finalize op from a
// completed upload session: the staging dir, the (already confined) typed
// destination, and the file count (for the task label).
type finalizeUploadRequest struct {
	Staging string          `json:"staging"`
	Dest    pathref.PathRef `json:"dest"`
	Files   int             `json:"files"`
	Phase   string          `json:"phase"`
}

// uploadSpec is the resolved finalize plan: exactly one of Local or S3 is set.
type uploadSpec struct {
	Local *localFinalize
	S3    *ops.S3UploadPlan
}

// localFinalize is the staging→local destination pair for a local finalize.
type localFinalize struct {
	Staging string
	Dest    string
}

// registerUploadOp wires the upload finalize operation into the task service.
// The roots factories are captured so the destination stays confined to the
// allowed folders and the configured S3 roots; the runner closes over the
// resolved plan. Local finalizes copy the staged tree into the target (see
// internal/upload.Finalize); S3 finalizes stream it into the bucket (see
// ops.S3UploadRun).
func registerUploadOp(svc *service.Service, roots func() *fs.Roots, s3roots func() *s3fs.Roots, cfg *config.Config) {
	svc.Register(service.UploadOperation, service.Op{
		Prepare: func(body []byte) (any, []byte, error) {
			var req finalizeUploadRequest
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, nil, fmt.Errorf("invalid upload finalize request: %w", err)
			}
			if strings.TrimSpace(req.Staging) == "" || !req.Dest.Valid() {
				return nil, nil, fmt.Errorf("upload finalize requires 'staging' and 'dest'")
			}
			spec := &uploadSpec{}
			var meta upload.FinalizeMeta
			meta.Staging = req.Staging
			meta.Files = req.Files
			meta.Phase = req.Phase
			if req.Dest.IsS3() {
				plan, err := ops.S3UploadResolve(context.Background(), s3roots(), req.Staging, req.Dest.Virtual())
				if err != nil {
					return nil, nil, err
				}
				spec.S3 = plan
				meta.Dest = req.Dest.Virtual()
			} else {
				if _, err := roots().Resolve(req.Dest.Path); err != nil {
					return nil, nil, err
				}
				spec.Local = &localFinalize{Staging: req.Staging, Dest: req.Dest.Path}
				meta.Dest = req.Dest.Path
			}
			metaBytes, _ := json.Marshal(meta)
			return spec, metaBytes, nil
		},
		Run: func(ctx context.Context, spec any, prog *task.Progression) error {
			s := spec.(*uploadSpec)
			if s.S3 != nil {
				return ops.S3UploadRun(ctx, s.S3, prog, &ops.S3CopyConfig{
					BufferSize: cfg.FinalizeBufferSizeBytes(),
					TmpDir:     cfg.TMPDir,
				}, s3roots())
			}
			return upload.Finalize(ctx, s.Local.Staging, s.Local.Dest, prog, &upload.FinalizeConfig{
				BufferSize: cfg.FinalizeBufferSizeBytes(),
			})
		},
	})
}
