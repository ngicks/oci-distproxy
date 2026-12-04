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

			got := cfg.Redacted()
			if got.Store.Url != tc.want {
				t.Errorf("Redacted().Store.Url = %q, want %q", got.Store.Url, tc.want)
			}

			if strings.Contains(got.Store.Url, "secret") {
				t.Errorf("Redacted().Store.Url = %q shows the secret", got.Store.Url)
			}

			if cfg.Store.Url != tc.raw {
				t.Errorf("Redacted changed the config to %q", cfg.Store.Url)
			}
		})
	}
}
