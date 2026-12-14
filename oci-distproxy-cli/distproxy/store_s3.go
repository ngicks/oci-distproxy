package distproxy

import (
	"context"
	"fmt"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/s3driver"
)

// openS3Store opens the store below the prefix of an S3 bucket. It sends one
// request to the bucket, so a missing bucket or refused credentials fail here
// instead of at the first request of a client.
//
// No read-only wrapper exists for the driver. A read-only server relies on
// the registry, which rejects writes with 405, and on the export drivers and
// registrylayout, which write nothing at start or on reads.
func openS3Store(ctx context.Context, cfg S3Config) (openedStore, error) {
	location := s3Location(cfg)

	d, err := s3driver.New(ctx, s3driver.Config{
		Bucket:    cfg.Bucket,
		Prefix:    cfg.Prefix,
		Region:    cfg.Region,
		Endpoint:  cfg.Endpoint,
		PathStyle: cfg.PathStyle,
	})
	if err != nil {
		return openedStore{}, fmt.Errorf("open %s: %w", location, err)
	}

	return openedStore{
		inner:    d,
		location: location,
		close:    func(bool) error { return nil },
	}, nil
}

func s3Location(cfg S3Config) string {
	return fmt.Sprintf("s3 bucket %q prefix %q", cfg.Bucket, cfg.Prefix)
}

// validate refuses the options of an s3 store without a bucket. An option
// that does nothing would hide a mistake in the config. Error messages name
// the store flags with the prefix flags.
func (c S3Config) validate(flags storeFlags) error {
	if c.Bucket != "" {
		return nil
	}

	for _, o := range []struct {
		name string
		set  bool
	}{
		{"s3-prefix", c.Prefix != ""},
		{"s3-region", c.Region != ""},
		{"s3-endpoint", c.Endpoint != ""},
		{"s3-path-style", c.PathStyle},
	} {
		if o.set {
			bucket := flags.flag("s3-bucket")

			return fmt.Errorf(
				"%s is set without %s: set %s to use an s3 store",
				flags.flag(o.name), bucket, bucket,
			)
		}
	}

	return nil
}
