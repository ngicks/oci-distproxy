package distproxy

import (
	"io"
	"strings"
	"testing"
)

func TestServeUrlInvalid(t *testing.T) {
	for _, tc := range []struct {
		name    string
		store   StoreConfig
		wantErr []string
	}{
		{
			name:    "registry layout",
			store:   StoreConfig{Url: "http://127.0.0.1:1/", Layout: "registry"},
			wantErr: []string{"--url", `"flat"`, "--layout flat"},
		},
		{
			name:    "scheme",
			store:   StoreConfig{Url: "ftp://u:secret@127.0.0.1/", Layout: "flat"},
			wantErr: []string{`"ftp"`, "http or https"},
		},
		{
			name:    "parse",
			store:   StoreConfig{Url: "http://u:secret@[::1/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "unreachable",
			store:   StoreConfig{Url: "http://u:secret@127.0.0.1:1/store/", Layout: "flat"},
			wantErr: []string{`store url "http://127.0.0.1:1/store/"`},
		},
		{
			name:    "no host",
			store:   StoreConfig{Url: "http:///store/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "user info without slashes",
			store:   StoreConfig{Url: "u:secret@127.0.0.1/store/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "opaque http url",
			store:   StoreConfig{Url: "http:u:secret@127.0.0.1/store/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "one slash",
			store:   StoreConfig{Url: "http:/u:secret@127.0.0.1/store/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "one slash other scheme",
			store:   StoreConfig{Url: "ftp:/u:secret@127.0.0.1/store/", Layout: "flat"},
			wantErr: []string{"not a valid url"},
		},
		{
			name:    "signed query",
			store:   StoreConfig{Url: "http://127.0.0.1:1/store/?sig=secret", Layout: "flat"},
			wantErr: []string{`store url "http://127.0.0.1:1/store/"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store = tc.store
			cfg.Serve.Addr = "127.0.0.1:0"

			err := Serve(testDeadline(t), cfg, io.Discard)
			if err == nil {
				t.Fatal("Serve = nil, want an error")
			}

			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "u:") {
				t.Errorf("error %q shows the user info of the url", err)
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
		})
	}
}
