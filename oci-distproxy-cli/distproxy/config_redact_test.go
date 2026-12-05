package distproxy

import (
	"strings"
	"testing"
)

func TestConfigRedacted(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"http://127.0.0.1:8000/store/", "http://127.0.0.1:8000/store/"},
		{"https://user:secret@host/store/", "https://user:xxxxx@host/store/"},
		{"https://user@host/store/", "https://user@host/store/"},
		{"https://host/store/?sig=secret", "https://host/store/?xxxxx"},
		{"https://host/store/#secret", "https://host/store/#xxxxx"},
		{"https://user:secret@host/s/?sig=secret#secret", "https://user:xxxxx@host/s/?xxxxx#xxxxx"},
		{"user:secret@host/store/", urlPlaceholder},
		{"http:/user:secret@host/store/", urlPlaceholder},
		{"http://user:secret@host:port/%zz", urlPlaceholder},
		{"/store/secret", urlPlaceholder},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store.Url = tc.raw
			cfg.Store.S3.Endpoint = tc.raw

			got := cfg.Redacted()

			for name, v := range map[string]string{
				"Store.Url":         got.Store.Url,
				"Store.S3.Endpoint": got.Store.S3.Endpoint,
			} {
				if v != tc.want {
					t.Errorf("Redacted().%s = %q, want %q", name, v, tc.want)
				}

				if strings.Contains(v, "secret") {
					t.Errorf("Redacted().%s = %q shows the secret", name, v)
				}
			}

			if cfg.Store.Url != tc.raw || cfg.Store.S3.Endpoint != tc.raw {
				t.Errorf(
					"Redacted changed the config to %q and %q",
					cfg.Store.Url,
					cfg.Store.S3.Endpoint,
				)
			}
		})
	}
}
