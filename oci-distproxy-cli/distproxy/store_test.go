package distproxy

import (
	"errors"
	"strings"
	"testing"
)

func TestStoreConfigValidate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     StoreConfig
		wantErr []string
	}{
		{name: "dir", cfg: StoreConfig{Dir: "d", Layout: "registry"}},
		{name: "tar", cfg: StoreConfig{Tar: "t.tar", Layout: "flat"}},
		{name: "url", cfg: StoreConfig{Url: "http://h/", Layout: "flat"}},
		{name: "modified-oci", cfg: StoreConfig{Dir: "d", Layout: "modified-oci"}},
		{
			name:    "none",
			cfg:     StoreConfig{Layout: "registry"},
			wantErr: []string{"--dir", "store.dir", "OCI_DISTPROXY_STORE_DIR"},
		},
		{
			name:    "dir and tar",
			cfg:     StoreConfig{Dir: "d", Tar: "t.tar", Layout: "registry"},
			wantErr: []string{"--dir and --tar are set"},
		},
		{
			name:    "all three",
			cfg:     StoreConfig{Dir: "d", Tar: "t.tar", Url: "http://h/", Layout: "registry"},
			wantErr: []string{"--dir and --tar and --url are set"},
		},
		{
			name:    "unknown layout",
			cfg:     StoreConfig{Dir: "d", Layout: "tarball"},
			wantErr: []string{`"tarball"`, `"registry"`, `"modified-oci"`, `"flat"`},
		},
		{
			name:    "empty layout",
			cfg:     StoreConfig{Dir: "d"},
			wantErr: []string{`""`, `"registry"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout, err := tc.cfg.validate()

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

func TestStoreConfigValidateNone(t *testing.T) {
	_, err := StoreConfig{Layout: "registry"}.validate()
	if !errors.Is(err, errNoStore) {
		t.Errorf("validate = %v, want %v", err, errNoStore)
	}
}
