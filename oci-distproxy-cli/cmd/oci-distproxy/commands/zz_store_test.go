package commands

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

var s3Flags = []string{
	"--s3-bucket",
	"--s3-prefix",
	"--s3-region",
	"--s3-endpoint",
	"--s3-path-style",
}

func TestHelpListsS3Flags(t *testing.T) {
	for _, sub := range []string{"serve", "prune"} {
		cmd := rootCmd()

		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetArgs([]string{sub, "--help"})

		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%s --help: %v", sub, err)
		}

		for _, want := range s3Flags {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%s --help does not list %s:\n%s", sub, want, stdout.String())
			}
		}
	}
}

// TestS3FlagsReachTheConfig sets each s3 flag without --s3-bucket, which
// the store validation refuses by naming the flag.
func TestS3FlagsReachTheConfig(t *testing.T) {
	for _, sub := range []string{"serve", "prune"} {
		for _, flag := range []string{
			"--s3-prefix=p", "--s3-region=r", "--s3-endpoint=http://e", "--s3-path-style",
		} {
			cmd := rootCmd()
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs([]string{
				sub,
				"--config", filepath.Join(t.TempDir(), "absent.yaml"),
				"--dir", t.TempDir(),
				"--layout", "flat",
				flag,
			})

			name, _, _ := strings.Cut(flag, "=")

			err := cmd.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), name+" is set without --s3-bucket") {
				t.Errorf("%s %s: %v, want a refusal naming %s", sub, flag, err, name)
			}
		}
	}
}

// TestConfigShowsS3WithoutCredentials sets the s3 section and the AWS
// credentials through the environment.
func TestConfigShowsS3WithoutCredentials(t *testing.T) {
	for k, v := range map[string]string{
		"OCI_DISTPROXY_STORE_S3_BUCKET":     "images",
		"OCI_DISTPROXY_STORE_S3_PREFIX":     "stores/a",
		"OCI_DISTPROXY_STORE_S3_PATH_STYLE": "true",
		"AWS_ACCESS_KEY_ID":                 "access-key-value",
		"AWS_SECRET_ACCESS_KEY":             "secret-key-value",
	} {
		t.Setenv(k, v)
	}

	cmd := rootCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "config"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("config: %v", err)
	}

	for _, want := range []string{
		`"bucket": "images"`, `"prefix": "stores/a"`, `"path_style": true`,
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("config =\n%s\nwant it to contain %s", stdout.String(), want)
		}
	}

	for _, secret := range []string{"access-key-value", "secret-key-value"} {
		if strings.Contains(stdout.String(), secret) {
			t.Errorf("config =\n%s\nshows %s", stdout.String(), secret)
		}
	}
}

// TestConfigShowsCopySides sets the copy sections through the environment,
// a credential in the destination url included.
func TestConfigShowsCopySides(t *testing.T) {
	t.Setenv("OCI_DISTPROXY_COPY_SRC_DIR", "/stores/durable")
	t.Setenv("OCI_DISTPROXY_COPY_DEST_URL", "https://user:secret-pass@files.example/export/")
	t.Setenv("OCI_DISTPROXY_SKOPEO_BIN", "/opt/skopeo")
	t.Setenv("OCI_DISTPROXY_ORAS_BIN", "/opt/oras")

	cmd := rootCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--config", filepath.Join(t.TempDir(), "absent.yaml"), "config"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("config: %v", err)
	}

	for _, want := range []string{
		`"dir": "/stores/durable"`,
		`"url": "https://user:xxxxx@files.example/export/"`,
		`"bin": "/opt/skopeo"`,
		`"bin": "/opt/oras"`,
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("config =\n%s\nwant it to contain %s", stdout.String(), want)
		}
	}

	if strings.Contains(stdout.String(), "secret-pass") {
		t.Errorf("config =\n%s\nshows the password", stdout.String())
	}
}

func TestConfigHelpListsCopySides(t *testing.T) {
	cmd := rootCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"config", "--help"})

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("config --help: %v", err)
	}

	for _, want := range []string{
		"(copy.src.dir)", "(copy.dest.s3.bucket)", "(copy.src_remote)", "(skopeo.bin)",
		"(gpg.sign.key)", "(gpg.verify.fingerprints)", "(oras.bin)",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("config --help does not list %s:\n%s", want, stdout.String())
		}
	}
}
