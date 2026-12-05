// Package s3impl builds the registry's s3-aws driver with an exact Stat.
//
// The package is the shared core of the public s3driver package and of the
// test service in s3test. Only s3test passes static credentials, so the
// public configuration never carries a secret.
package s3impl

import (
	"context"
	"fmt"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
	s3aws "github.com/distribution/distribution/v3/registry/storage/driver/s3-aws"
)

// DefaultEndpointRegion is the region used to sign requests to an endpoint
// when no region is set. S3-compatible services need some region for
// signature version 4, and most of them accept us-east-1.
const DefaultEndpointRegion = "us-east-1"

// Params configures New. The fields mirror s3driver.Config.
type Params struct {
	Bucket    string
	Prefix    string
	Region    string
	Endpoint  string
	PathStyle bool
	// AccessKey and SecretKey select static credentials. Both empty select
	// the default credential chain of the AWS SDK.
	AccessKey string
	SecretKey string
}

// New returns the s3-aws driver for p wrapped with an exact Stat.
//
// New sends one cheap request to the bucket, so a missing bucket, a missing
// permission and an unreachable endpoint fail here with an error that says
// which of them it is. An empty bucket or prefix is a valid new store.
func New(ctx context.Context, p Params) (storagedriver.StorageDriver, error) {
	params, where, err := parameters(p)
	if err != nil {
		return nil, err
	}

	inner, err := s3aws.FromParameters(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("s3driver: configure bucket %q at %s: %w", p.Bucket, where, err)
	}

	d := exactStat{StorageDriver: inner}

	if err := probe(ctx, d, p.Bucket, where); err != nil {
		return nil, err
	}

	return d, nil
}
