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
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/service/s3"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3impl"
)

const shortSkip = "s3test: S3 tests run versitygw and skip in short mode"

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
// either way, and outside Linux. A package whose tests each need a service
// shares one through Shared instead.
func Start(t testing.TB) *Service {
	t.Helper()

	if testing.Short() {
		t.Skip(shortSkip)
	}

	p, err := launch(t.Logf)
	if err != nil {
		failOrSkip(t, err)
	}

	t.Cleanup(func() {
		if err := p.stop(); err != nil {
			t.Error(err)
		}
	})

	return p.svc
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

// PutObject stores content under key in bucket with the S3 API. Tests use
// it for objects that another S3 client wrote, such as keys the registry
// drivers refuse as paths.
func (s *Service) PutObject(t testing.TB, bucket, key string, content []byte) {
	t.Helper()

	_, err := s.client.PutObjectWithContext(t.Context(), &s3.PutObjectInput{
		Bucket: new(bucket),
		Key:    new(key),
		Body:   bytes.NewReader(content),
	})
	if err != nil {
		t.Fatalf("s3test: put %s/%s: %v", bucket, key, err)
	}
}

// GetObject returns the content of key in bucket with the S3 API.
func (s *Service) GetObject(t testing.TB, bucket, key string) []byte {
	t.Helper()

	out, err := s.client.GetObjectWithContext(t.Context(), &s3.GetObjectInput{
		Bucket: new(bucket),
		Key:    new(key),
	})
	if err != nil {
		t.Fatalf("s3test: get %s/%s: %v", bucket, key, err)
	}
	defer out.Body.Close()

	b, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("s3test: read %s/%s: %v", bucket, key, err)
	}

	return b
}

// Keys returns every key of bucket with the S3 API, in lexical order.
func (s *Service) Keys(t testing.TB, bucket string) []string {
	t.Helper()

	var keys []string

	err := s.client.ListObjectsV2PagesWithContext(t.Context(), &s3.ListObjectsV2Input{
		Bucket: new(bucket),
	}, func(page *s3.ListObjectsV2Output, _ bool) bool {
		for _, o := range page.Contents {
			keys = append(keys, *o.Key)
		}

		return true
	})
	if err != nil {
		t.Fatalf("s3test: list %s: %v", bucket, err)
	}

	return keys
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

// process is a started versitygw and the function that stops it.
type process struct {
	svc  *Service
	stop func() error
}

// skipError is a reason to skip the tests that need a service rather than
// fail them: no way to run versitygw, or no platform support.
type skipError string

func (e skipError) Error() string { return string(e) }

func failOrSkip(t testing.TB, err error) {
	t.Helper()

	if skip, ok := errors.AsType[skipError](err); ok {
		t.Skip(string(skip))
	}

	t.Fatal(err)
}
