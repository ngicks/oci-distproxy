package distproxy

import (
	"strings"
	"testing"
)

func TestStoreConfigValidateS3(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     StoreConfig
		wantErr []string
	}{
		{name: "bucket", cfg: StoreConfig{S3: S3Config{Bucket: "b"}, Layout: "registry"}},
		{
			name: "every s3 key",
			cfg: StoreConfig{
				S3: S3Config{
					Bucket: "b", Prefix: "p", Region: "r", Endpoint: "http://e", PathStyle: true,
				},
				Layout: "flat",
			},
		},
		{
			name:    "dir and bucket",
			cfg:     StoreConfig{Dir: "d", S3: S3Config{Bucket: "b"}, Layout: "flat"},
			wantErr: []string{"--dir and --s3-bucket are set", "--s3-bucket"},
		},
		{
			name:    "url and bucket",
			cfg:     StoreConfig{Url: "http://h/", S3: S3Config{Bucket: "b"}, Layout: "flat"},
			wantErr: []string{"--url and --s3-bucket are set"},
		},
		{
			name:    "prefix without bucket",
			cfg:     StoreConfig{Dir: "d", S3: S3Config{Prefix: "p"}, Layout: "flat"},
			wantErr: []string{"--s3-prefix is set without --s3-bucket"},
		},
		{
			name:    "region without bucket",
			cfg:     StoreConfig{S3: S3Config{Region: "r"}, Layout: "flat"},
			wantErr: []string{"--s3-region is set without --s3-bucket"},
		},
		{
			name:    "endpoint without bucket",
			cfg:     StoreConfig{S3: S3Config{Endpoint: "http://e"}, Layout: "flat"},
			wantErr: []string{"--s3-endpoint is set without --s3-bucket"},
		},
		{
			name:    "path style without bucket",
			cfg:     StoreConfig{S3: S3Config{PathStyle: true}, Layout: "flat"},
			wantErr: []string{"--s3-path-style is set without --s3-bucket"},
		},
		{
			name:    "none",
			cfg:     StoreConfig{Layout: "flat"},
			wantErr: []string{"--s3-bucket"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout, err := tc.cfg.validate("")

			if tc.wantErr == nil {
				if err != nil || string(layout) != tc.cfg.Layout {
					t.Errorf("validate = %q, %v, want %q, nil", layout, err, tc.cfg.Layout)
				}

				return
			}

			if err == nil {
				t.Fatalf("validate = %q, nil, want an error", layout)
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
		})
	}
}
