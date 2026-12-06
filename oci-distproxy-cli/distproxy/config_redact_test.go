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
			for _, store := range []*StoreConfig{&cfg.Store, &cfg.Copy.Src, &cfg.Copy.Dest} {
				store.Url = tc.raw
				store.S3.Endpoint = tc.raw
			}

			got := cfg.Redacted()

			for name, v := range map[string]string{
				"Store.Url":             got.Store.Url,
				"Store.S3.Endpoint":     got.Store.S3.Endpoint,
				"Copy.Src.Url":          got.Copy.Src.Url,
				"Copy.Src.S3.Endpoint":  got.Copy.Src.S3.Endpoint,
				"Copy.Dest.Url":         got.Copy.Dest.Url,
				"Copy.Dest.S3.Endpoint": got.Copy.Dest.S3.Endpoint,
			} {
				if v != tc.want {
					t.Errorf("Redacted().%s = %q, want %q", name, v, tc.want)
				}

				if strings.Contains(v, "secret") {
					t.Errorf("Redacted().%s = %q shows the secret", name, v)
				}
			}

			for _, store := range []StoreConfig{cfg.Store, cfg.Copy.Src, cfg.Copy.Dest} {
				if store.Url != tc.raw || store.S3.Endpoint != tc.raw {
					t.Errorf(
						"Redacted changed the config to %q and %q",
						store.Url,
						store.S3.Endpoint,
					)
				}
			}
		})
	}
}
