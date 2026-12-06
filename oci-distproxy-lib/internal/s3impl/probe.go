package s3impl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go/aws/awserr"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

// probeTimeout bounds the first request of New. The SDK retries a refused
// connection with backoff, and an unreachable host would otherwise hang
// until the dial timeout of every retry.
const probeTimeout = 30 * time.Second

// probe stats the root of the store, which costs one HEAD and one listing
// of at most one key. FromParameters sends nothing, so this is the first
// request to the service.
func probe(ctx context.Context, d storagedriver.StorageDriver, bucket, where string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	_, err := d.Stat(ctx, "/")
	if err == nil {
		return nil
	}

	return classify(err, bucket, where)
}

// Codes that S3 and compatible services send for a refused request.
var deniedCodes = []string{
	"AccessDenied",
	"AllAccessDisabled",
	"ExpiredToken",
	"Forbidden",
	"InvalidAccessKeyId",
	"InvalidToken",
	"SignatureDoesNotMatch",
}

// classify turns a probe error into a message that names the bucket, the
// service and the kind of failure. The SDK errors carry no credentials, and
// the endpoint url was checked to carry no user info.
func classify(err error, bucket, where string) error {
	detail := err
	// base.Base wraps untyped driver errors in storagedriver.Error, which has
	// no Unwrap method.
	if se, ok := errors.AsType[storagedriver.Error](err); ok && se.Detail != nil {
		detail = se.Detail
	}

	var (
		code   string
		status int
	)

	if ae, ok := errors.AsType[awserr.Error](detail); ok {
		code = ae.Code()
	}

	if rf, ok := errors.AsType[awserr.RequestFailure](detail); ok {
		status = rf.StatusCode()
	}

	switch {
	case code == "NoSuchBucket":
		return fmt.Errorf("s3driver: bucket %q does not exist at %s: %w", bucket, where, detail)
	case slices.Contains(deniedCodes, code) ||
		status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf(
			"s3driver: access to bucket %q at %s denied: check the credentials: %w",
			bucket, where, detail,
		)
	case code == "NoCredentialProviders":
		return fmt.Errorf(
			"s3driver: no credentials for bucket %q at %s: the AWS default chain found none"+
				" in the environment, the shared credentials file or an instance role: %w",
			bucket, where, detail,
		)
	case isUnreachable(code, detail):
		return fmt.Errorf("s3driver: cannot reach %s for bucket %q: %w", where, bucket, detail)
	default:
		return fmt.Errorf("s3driver: check bucket %q at %s: %w", bucket, where, detail)
	}
}

func isUnreachable(code string, err error) bool {
	if code == "RequestError" || code == "RequestCanceled" {
		return true
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	_, ok := errors.AsType[net.Error](err)

	return ok
}
