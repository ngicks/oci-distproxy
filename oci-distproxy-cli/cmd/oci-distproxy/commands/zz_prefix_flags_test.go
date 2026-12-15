package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

func TestCopyFlagsRegisterBothSides(t *testing.T) {
	cmd := &cobra.Command{Use: "copy"}
	registerCopyFlags(cmd)

	for _, side := range []string{"src-", "dest-"} {
		for _, name := range []string{
			"dir", "tar", "url", "url-write", "stage-dir", "layout",
			"s3-bucket", "s3-prefix", "s3-region", "s3-endpoint", "s3-path-style", "ssh",
		} {
			f := cmd.Flags().Lookup(side + name)
			if f == nil {
				t.Errorf("flag --%s%s is not defined", side, name)
				continue
			}

			if f.Shorthand != "" {
				t.Errorf("flag --%s%s has the shorthand %q", side, name, f.Shorthand)
			}
		}
	}

	for _, name := range []string{"src-remote", "dest-remote"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("flag --%s is not defined", name)
		}
	}

	for _, name := range []string{"dir", "s3-bucket", "src-src-dir", "src-ssh-bin", "ssh-bin"} {
		if cmd.Flags().Lookup(name) != nil {
			t.Errorf("flag --%s is defined", name)
		}
	}
}

func TestCopyFlagsUsage(t *testing.T) {
	cmd := &cobra.Command{Use: "copy"}
	registerCopyFlags(cmd)

	for name, want := range map[string]string{
		"src-dir":        "source: store directory",
		"dest-s3-bucket": "destination: bucket of an s3 store",
		"dest-stage-dir": "destination: local directory for --dest-url-write uploads",
	} {
		if got := cmd.Flags().Lookup(name).Usage; !strings.HasPrefix(got, want) {
			t.Errorf("usage of --%s = %q, want prefix %q", name, got, want)
		}
	}
}

func TestCopyFlagsReadBack(t *testing.T) {
	cmd := &cobra.Command{Use: "copy"}
	registerCopyFlags(cmd)

	if err := cmd.Flags().Parse([]string{
		"--src-dir", "/src",
		"--src-layout", "flat",
		"--dest-s3-bucket", "images",
		"--dest-s3-path-style",
		"--dest-url-write",
		"--dest-remote=false",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := copyFlags(cmd)
	if err != nil {
		t.Fatal(err)
	}

	want := distproxy.CopyConfigPartial{
		Src: und.Defined(distproxy.StoreConfigPartial{
			Dir:    und.Defined("/src"),
			Layout: und.Defined("flat"),
			S3:     und.Defined(distproxy.S3ConfigPartial{}),
		}),
		Dest: und.Defined(distproxy.StoreConfigPartial{
			UrlWrite: und.Defined(true),
			S3: und.Defined(distproxy.S3ConfigPartial{
				Bucket:    und.Defined("images"),
				PathStyle: und.Defined(true),
			}),
		}),
		DestRemote: und.Defined(false),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("copyFlags = %+v, want %+v", got, want)
	}
}
