// Package s3fs implements the S3-compatible filesystem layer for
// FileToaster: it builds one AWS SDK client per configured S3 root, maps
// virtual paths (/s3/{root-name}/...) to bucket object keys with strict
// containment and traversal protection, and exposes the core directory
// operations (list, info, mkdir, rename) with the same entry/file-info
// contracts the local fs package uses.
package s3fs

import (
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"filetoaster/internal/config"
)

// defaultRegion is the signing region used when a root does not configure one.
// Most S3-compatible services accept it regardless of their real placement.
const defaultRegion = "us-east-1"

// NewClient builds an S3 client for a resolved root (credentials already
// resolved from env vars by config.Load). It works against both AWS S3 (no
// endpoint set) and S3-compatible services (MinIO, DigitalOcean Spaces,
// Wasabi, ...) via a custom BaseEndpoint. Custom endpoints use path-style
// addressing, which every major S3-compatible implementation supports and
// virtual-host addressing does not always.
func NewClient(root config.S3CompatibleRoot) (*s3.Client, error) {
	if root.AccessKey == "" || root.SecretKey == "" {
		return nil, fmt.Errorf("s3 root %q: access key and secret key are required", root.Name)
	}
	region := root.Region
	if region == "" {
		region = defaultRegion
	}
	cfg := aws.Config{
		Region:      region,
		Credentials: credentials.NewStaticCredentialsProvider(root.AccessKey, root.SecretKey, ""),
	}
	var opts []func(*s3.Options)
	if endpoint := root.Endpoint; endpoint != "" {
		ep := endpoint
		opts = append(opts, func(o *s3.Options) {
			o.BaseEndpoint = &ep
			o.UsePathStyle = true
		})
	}
	return s3.NewFromConfig(cfg, opts...), nil
}
