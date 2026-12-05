package s3impl

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws/awserr"
	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"
)

func TestParameters(t *testing.T) {
	cases := []struct {
		name      string
		params    Params
		want      map[string]any
		wantWhere string
	}{
		{
			name:   "aws",
			params: Params{Bucket: "b", Prefix: "/a//b/", Region: "eu-west-1"},
			want: map[string]any{
				"bucket": "b", "rootdirectory": "a/b", "region": "eu-west-1",
				"forcepathstyle": false, "accelerate": false,
			},
			wantWhere: "AWS S3 region eu-west-1",
		},
		{
			name:   "http endpoint defaults the region",
			params: Params{Bucket: "b", Endpoint: "http://127.0.0.1:7070/", PathStyle: true},
			want: map[string]any{
				"bucket": "b", "rootdirectory": "", "region": DefaultEndpointRegion,
				"forcepathstyle": true, "accelerate": false,
				"regionendpoint": "http://127.0.0.1:7070", "secure": false,
			},
			wantWhere: "endpoint http://127.0.0.1:7070",
		},
		{
			name: "https endpoint with region and static credentials",
			params: Params{
				Bucket:    "b",
				Endpoint:  "https://s3.example.com",
				Region:    "r",
				AccessKey: "ak",
				SecretKey: "sk",
			},
			want: map[string]any{
				"bucket": "b", "rootdirectory": "", "region": "r",
				"forcepathstyle": false, "accelerate": false,
				"regionendpoint": "https://s3.example.com", "secure": true,
				"accesskey": "ak", "secretkey": "sk",
			},
			wantWhere: "endpoint https://s3.example.com",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, where, err := parameters(tc.params)
			if err != nil {
				t.Fatalf("parameters: %v", err)
			}

			if !maps.Equal(got, tc.want) {
				t.Errorf("parameters:\ngot  %v\nwant %v", got, tc.want)
			}

			if where != tc.wantWhere {
				t.Errorf("where: got %q, want %q", where, tc.wantWhere)
			}
		})
	}
}

func TestParametersErrors(t *testing.T) {
	cases := []struct {
		name    string
		params  Params
		wantSub string
	}{
		{"no bucket", Params{Region: "r"}, "no bucket name"},
		{"no region and no endpoint", Params{Bucket: "b"}, "no region"},
		{"dot segment", Params{Bucket: "b", Region: "r", Prefix: "a/../b"}, `the segment ".."`},
		{"bare host and port", Params{Bucket: "b", Endpoint: "127.0.0.1:7070"}, "needs the scheme"},
		{"bare host name", Params{Bucket: "b", Endpoint: "minio:9000"}, "needs the scheme"},
		{"other scheme", Params{Bucket: "b", Endpoint: "ftp://host"}, "must be http or https"},
		{"no host", Params{Bucket: "b", Endpoint: "http://"}, "no host"},
		{"path", Params{Bucket: "b", Endpoint: "http://host/sub"}, "only scheme, host and port"},
		{
			"user info",
			Params{Bucket: "b", Endpoint: "http://user:hunter2@host"},
			"must not contain user info",
		},
		{
			"bad port",
			Params{Bucket: "b", Endpoint: "http://user:hunter2@host:x"},
			"invalid endpoint url",
		},
		{
			"user info without scheme",
			Params{Bucket: "b", Endpoint: "user:hunter2@host:9000"},
			"needs the scheme",
		},
		{
			"signed query",
			Params{Bucket: "b", Endpoint: "http://host/?X-Amz-Signature=hunter2"},
			"only scheme, host and port",
		},
		{
			"password in the path of a url without host",
			Params{Bucket: "b", Endpoint: "http:/user:hunter2@host://x"},
			"no host",
		},
		{
			"password with a slash",
			Params{Bucket: "b", Endpoint: "http://user:hunter2/x@host"},
			"invalid endpoint url",
		},
		{
			"numeric password with a slash",
			Params{Bucket: "b", Endpoint: "http://user:31415926/x@host"},
			"only scheme, host and port",
		},
		{
			"other scheme with a signed query",
			Params{Bucket: "b", Endpoint: "ftp://host/?sig=hunter2"},
			"must be http or https",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parameters(tc.params)
			if err == nil {
				t.Fatal("parameters: expected an error, got nil")
			}

			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q does not contain %q", err, tc.wantSub)
			}

			for _, secret := range []string{"hunter2", "31415926"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q echoes the password of the endpoint", err)
				}
			}
		})
	}
}

func TestClassify(t *testing.T) {
	const (
		bucket = "bkt"
		where  = "endpoint http://h:1"
	)

	cases := []struct {
		name    string
		err     error
		wantSub string
	}{
		{
			"missing bucket",
			awserr.NewRequestFailure(awserr.New("NoSuchBucket", "gone", nil), 404, "id"),
			`bucket "bkt" does not exist at endpoint http://h:1`,
		},
		{
			"signature",
			awserr.NewRequestFailure(awserr.New("SignatureDoesNotMatch", "sig", nil), 403, "id"),
			`access to bucket "bkt" at endpoint http://h:1 denied`,
		},
		{
			"unknown code with 403",
			awserr.NewRequestFailure(awserr.New("Whatever", "x", nil), 403, "id"),
			"denied",
		},
		{
			"no credentials",
			awserr.New("NoCredentialProviders", "no valid providers in chain", nil),
			`no credentials for bucket "bkt"`,
		},
		{
			"request error",
			awserr.New("RequestError", "send request failed", errors.New("connection refused")),
			`cannot reach endpoint http://h:1 for bucket "bkt"`,
		},
		{
			"other",
			awserr.NewRequestFailure(awserr.New("InternalError", "x", nil), 500, "id"),
			`check bucket "bkt" at endpoint http://h:1`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The driver returns untyped errors wrapped by base.Base.
			err := classify(storagedriver.Error{DriverName: "s3aws", Detail: tc.err}, bucket, where)

			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q does not contain %q", err, tc.wantSub)
			}

			if !errors.Is(err, tc.err) {
				t.Errorf("error %q does not wrap the driver error", err)
			}
		})
	}
}
