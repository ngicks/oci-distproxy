package s3driver_test

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/s3driver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3impl"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/s3test"
)

func TestNewConfigErrors(t *testing.T) {
	cases := []struct {
		name    string
		cfg     s3driver.Config
		wantSub string
	}{
		{"no bucket", s3driver.Config{Region: "us-east-1"}, "no bucket name"},
		{"no region and no endpoint", s3driver.Config{Bucket: "b"}, "no region"},
		{
			"bare endpoint",
			s3driver.Config{Bucket: "b", Endpoint: "127.0.0.1:7070"},
			"needs the scheme",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s3driver.New(t.Context(), tc.cfg)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("New: got %v, want an error containing %q", err, tc.wantSub)
			}
		})
	}
}

func TestPrefixKeys(t *testing.T) {
	svc := s3test.Start(t)

	cases := []struct {
		prefix string
		want   string
	}{
		{"", "refset.json"},
		{"stores/a", "stores/a/refset.json"},
		{"/stores//a/", "stores/a/refset.json"},
	}

	for _, tc := range cases {
		t.Run("prefix="+tc.prefix, func(t *testing.T) {
			bucket := svc.NewBucket(t)
			put(t, svc.Driver(t, bucket, tc.prefix), "/refset.json", "{}")

			if _, err := os.Stat(
				filepath.Join(svc.Dir, bucket, filepath.FromSlash(tc.want)),
			); err != nil {
				t.Errorf("backend file of key %s: %v", tc.want, err)
			}
		})
	}
}

func TestRegionDefault(t *testing.T) {
	svc := s3test.Start(t)
	params := svc.Params(svc.NewBucket(t), "")

	// versitygw rejects a signature for another region than its own, so the
	// default region is what makes the first case pass.
	params.Region = "eu-west-1"
	if _, err := s3impl.New(t.Context(), params); err == nil {
		t.Fatal("New with region eu-west-1: expected an error, got nil")
	}

	params.Region = ""
	if _, err := s3impl.New(t.Context(), params); err != nil {
		t.Errorf("New without a region: %v", err)
	}
}

// TestNewDefaultChain runs the public New, which reads credentials only
// from the default chain of the AWS SDK. t.Setenv keeps it from running in
// parallel with other tests.
func TestNewDefaultChain(t *testing.T) {
	svc := s3test.Start(t)
	bucket := svc.NewBucket(t)
	missing := filepath.Join(t.TempDir(), "missing")

	for _, kv := range [][2]string{
		{"AWS_SESSION_TOKEN", ""},
		{"AWS_PROFILE", ""},
		{"AWS_SDK_LOAD_CONFIG", ""},
		{"AWS_SHARED_CREDENTIALS_FILE", missing},
		{"AWS_CONFIG_FILE", missing},
		{"AWS_EC2_METADATA_DISABLED", "true"},
		{"AWS_ACCESS_KEY_ID", ""},
		{"AWS_SECRET_ACCESS_KEY", ""},
	} {
		t.Setenv(kv[0], kv[1])
	}

	cfg := s3driver.Config{
		Bucket:    bucket,
		Prefix:    "chain",
		Endpoint:  svc.Endpoint,
		PathStyle: true,
	}

	_, err := s3driver.New(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), `no credentials for bucket "`+bucket+`"`) {
		t.Errorf("New without credentials: got %v, want a no credentials error", err)
	}

	t.Logf("New without credentials: %v", err)

	t.Setenv("AWS_ACCESS_KEY_ID", svc.AccessKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", svc.SecretKey)

	d, err := s3driver.New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("New with credentials in the environment: %v", err)
	}

	put(t, d, "/refset.json", "{}")

	if _, err := os.Stat(filepath.Join(svc.Dir, bucket, "chain", "refset.json")); err != nil {
		t.Errorf("backend file: %v", err)
	}
}

func TestPrefixIsolation(t *testing.T) {
	svc := s3test.Start(t)
	bucket := svc.NewBucket(t)

	a := svc.Driver(t, bucket, "store/a")
	ab := svc.Driver(t, bucket, "store/ab")
	root := svc.Driver(t, bucket, "")

	put(t, a, "/refset.json", "a")
	put(t, ab, "/blob", "ab")

	wantNotFound(t, ab, "/refset.json")
	wantNotFound(t, a, "/blob")

	for _, tc := range []struct {
		name string
		got  func() ([]string, error)
		want []string
	}{
		{"a", func() ([]string, error) { return a.List(t.Context(), "/") }, []string{"/refset.json"}},
		{"ab", func() ([]string, error) { return ab.List(t.Context(), "/") }, []string{"/blob"}},
		{
			"root",
			func() ([]string, error) { return root.List(t.Context(), "/store") },
			[]string{"/store/a", "/store/ab"},
		},
	} {
		got, err := tc.got()
		if err != nil {
			t.Fatalf("List %s: %v", tc.name, err)
		}

		slices.Sort(got)

		if !slices.Equal(got, tc.want) {
			t.Errorf("List %s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNewErrors(t *testing.T) {
	svc := s3test.Start(t)
	bucket := svc.NewBucket(t)
	where := "endpoint " + svc.Endpoint

	wrongSecret := svc.Params(bucket, "")
	wrongSecret.SecretKey = "wrong-secret-0123456789"

	closed := svc.Params(bucket, "")
	closed.Endpoint = "http://" + closedAddr(t)

	https := svc.Params(bucket, "")
	https.Endpoint = strings.Replace(svc.Endpoint, "http://", "https://", 1)

	cases := []struct {
		name    string
		params  s3impl.Params
		wantSub string
	}{
		{
			"missing bucket",
			svc.Params("s3test-missing", ""),
			`bucket "s3test-missing" does not exist at ` + where,
		},
		{
			"wrong secret key",
			wrongSecret,
			`access to bucket "` + bucket + `" at ` + where + " denied",
		},
		{
			"closed port",
			closed,
			"cannot reach endpoint " + closed.Endpoint + ` for bucket "` + bucket + `"`,
		},
		{
			"https to an http service",
			https,
			"cannot reach endpoint " + https.Endpoint,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			began := time.Now()

			_, err := s3impl.New(t.Context(), tc.params)
			if err == nil {
				t.Fatal("New: expected an error, got nil")
			}

			t.Logf("New failed after %v: %v", time.Since(began).Round(time.Millisecond), err)

			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error does not contain %q", tc.wantSub)
			}

			for _, secret := range []string{svc.SecretKey, wrongSecret.SecretKey} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error contains a secret key")
				}
			}
		})
	}
}

// closedAddr returns an address on which nothing listens.
func closedAddr(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	addr := l.Addr().(*net.TCPAddr)
	_ = l.Close()

	return net.JoinHostPort(addr.IP.String(), strconv.Itoa(addr.Port))
}
