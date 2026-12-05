// Package s3test runs versitygw as an S3 service for tests.
//
// Start runs versitygw v1.11.0 with "go run" outside this module, so no
// versitygw code enters a go.mod of this repository. When "go run" fails,
// Start uses a versitygw binary from PATH. The first run downloads and
// builds versitygw, which needs network access and takes about a minute.
// Later runs hit the Go build cache.
//
// The posix backend keeps every object as a file below a directory from
// t.TempDir. Tests that stream gigabytes need TMPDIR on a disk, not on a
// small tmpfs.
package s3test

import (
	"crypto/rand"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/service/s3"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3impl"
)

// Service is a running versitygw.
type Service struct {
	// Endpoint is the url of the service, such as "http://127.0.0.1:41234".
	Endpoint string
	Region   string
	// AccessKey and SecretKey are the root credentials of the service.
	AccessKey string
	SecretKey string
	// Dir is the root of the posix backend. The object key k of bucket b is
	// the file Dir/b/k.
	Dir string
	// MetadataMode is "xattr" or "sidecar": where versitygw keeps object
	// metadata.
	MetadataMode string

	client *s3.S3
}

// Start runs a versitygw for the test and stops it in t.Cleanup.
//
// Start skips the test in short mode, when versitygw cannot be started by
// either way, and outside Linux.
func Start(t testing.TB) *Service {
	t.Helper()

	if testing.Short() {
		t.Skip("s3test: S3 tests run versitygw and skip in short mode")
	}

	return start(t)
}

// NewBucket creates a bucket with a name unique to this call.
func (s *Service) NewBucket(t testing.TB) string {
	t.Helper()

	// rand.Text is base32, and its lower case is valid in a bucket name.
	name := "s3test-" + strings.ToLower(rand.Text())

	_, err := s.client.CreateBucketWithContext(t.Context(), &s3.CreateBucketInput{
		Bucket: new(name),
	})
	if err != nil {
		t.Fatalf("s3test: create bucket %s: %v", name, err)
	}

	return name
}

// Params returns the driver parameters for bucket and prefix on the
// service, with the static credentials of the service.
func (s *Service) Params(bucket, prefix string) s3impl.Params {
	return s3impl.Params{
		Bucket:    bucket,
		Prefix:    prefix,
		Region:    s.Region,
		Endpoint:  s.Endpoint,
		PathStyle: true,
		AccessKey: s.AccessKey,
		SecretKey: s.SecretKey,
	}
}

// Driver returns the s3driver driver for bucket and prefix on the service.
//
// The driver authenticates with the static credentials of the service
// instead of the default credential chain. The chain would read the
// developer's credentials, and a test can only replace them with t.Setenv,
// which forbids t.Parallel.
func (s *Service) Driver(t testing.TB, bucket, prefix string) storagedriver.StorageDriver {
	t.Helper()

	d, err := s3impl.New(t.Context(), s.Params(bucket, prefix))
	if err != nil {
		t.Fatalf("s3test: new driver: %v", err)
	}

	return d
}
