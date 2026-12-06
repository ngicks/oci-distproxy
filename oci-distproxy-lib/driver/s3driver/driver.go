// Package s3driver stores registry content in an S3-compatible bucket.
//
// The driver is the registry's s3-aws driver. Credentials come from the
// default credential chain of the AWS SDK only: the environment variables
// AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN, the shared
// credentials file selected by AWS_PROFILE and AWS_SHARED_CREDENTIALS_FILE,
// or an instance role. Config therefore holds no secret.
//
// Importing the package registers the s3-aws driver under the names "s3"
// and "s3aws" in the registry's driver factory.
package s3driver

import (
	"context"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3impl"
)

// Config names the bucket and the service of a store.
type Config struct {
	// Bucket is the bucket name. It is required.
	Bucket string
	// Prefix is the key prefix of the store inside the bucket. Leading,
	// trailing and repeated slashes are ignored, so "/a//b/" stores
	// "a/b/refset.json". The segments "." and ".." are rejected. Empty
	// stores at the bucket root.
	Prefix string
	// Region is the region of the bucket. It is required without Endpoint.
	// With Endpoint it defaults to us-east-1, because S3-compatible services
	// still need a region to sign requests.
	Region string
	// Endpoint is the url of an S3-compatible service, such as
	// "http://127.0.0.1:7070". It needs the scheme http or https, and the
	// scheme http turns TLS off. A bare "host:port", a path, a query and
	// user info are rejected. Empty selects AWS S3.
	Endpoint string
	// PathStyle puts the bucket in the url path instead of the host name.
	// Most S3-compatible services need it.
	PathStyle bool
}

// New returns the registry's s3-aws driver with an exact Stat.
//
// Stat of s3-aws reports a directory for every bare key prefix: "/refs"
// reads as a directory when only "/refset.json" exists. The returned driver
// confirms each directory with a listing of the exact path and reports a
// bare key prefix as not found. Stat of "/" reports a directory for every
// bucket that answers, even an empty one.
//
// New sends one request to the bucket. A missing bucket, refused
// credentials, missing credentials and an unreachable endpoint each fail
// with an error that names the bucket and the service.
func New(ctx context.Context, cfg Config) (storagedriver.StorageDriver, error) {
	return s3impl.New(ctx, s3impl.Params{
		Bucket:    cfg.Bucket,
		Prefix:    cfg.Prefix,
		Region:    cfg.Region,
		Endpoint:  cfg.Endpoint,
		PathStyle: cfg.PathStyle,
	})
}
