package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func TestRenderConfigRedactsStoreUrl(t *testing.T) {
	const raw = "https://user:secret@example.com/s/?sig=abc"

	cfg := distproxy.DefaultConfig()
	cfg.Store.Url = raw

	for _, tc := range []struct {
		format string
		want   string
	}{
		{"", `"url": "https://user:xxxxx@example.com/s/?xxxxx"`},
		{"{{.Store.Url}}", "https://user:xxxxx@example.com/s/?xxxxx\n"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			var buf bytes.Buffer
			if err := cli.RenderConfig(&buf, cfg, tc.format); err != nil {
				t.Fatalf("RenderConfig: %v", err)
			}

			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("RenderConfig =\n%s\nwant it to contain %s", buf.String(), tc.want)
			}

			for _, secret := range []string{"secret", "sig=abc"} {
				if strings.Contains(buf.String(), secret) {
					t.Errorf("RenderConfig =\n%s\nshows %s", buf.String(), secret)
				}
			}

			if cfg.Store.Url != raw {
				t.Errorf("RenderConfig changed the config to %q", cfg.Store.Url)
			}
		})
	}
}

func TestRenderConfigShowsUrlWriteKeys(t *testing.T) {
	cfg := distproxy.DefaultConfig()
	cfg.Store.Url = "http://127.0.0.1:8080/"
	cfg.Store.UrlWrite = true
	cfg.Store.StageDir = "/var/tmp/stage"

	var buf bytes.Buffer
	if err := cli.RenderConfig(&buf, cfg, ""); err != nil {
		t.Fatalf("RenderConfig: %v", err)
	}

	for _, want := range []string{`"url_write": true`, `"stage_dir": "/var/tmp/stage"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("RenderConfig =\n%s\nwant it to contain %s", buf.String(), want)
		}
	}
}
