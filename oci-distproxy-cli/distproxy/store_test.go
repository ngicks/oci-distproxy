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

func TestStoreConfigValidateNone(t *testing.T) {
	_, err := StoreConfig{Layout: "registry"}.validate("")
	if !errors.Is(err, errNoStore) {
		t.Errorf("validate = %v, want %v", err, errNoStore)
	}
}

// TestStoreFlagsInMessages checks the full text of the store errors for the
// bare store flags and for the prefixed flags of a skopeo copy side.
func TestStoreFlagsInMessages(t *testing.T) {
	type messages struct {
		twoLocations, urlWrite, stageDir, s3Prefix, noStore, layout, writable string
		tarLayout, urlLayout                                                  string
	}

	for _, tc := range []struct {
		flags storeFlags
		want  messages
	}{
		{
			flags: "",
			want: messages{
				twoLocations: "--dir and --tar are set: " +
					"set only one of --dir, --tar, --url, --s3-bucket and --ssh",
				urlWrite: "--url-write is set without --url: " +
					"--url-write writes to the file server of --url",
				stageDir: "--stage-dir is set without --url-write: " +
					"the stage directory serves --url-write only",
				s3Prefix: "--s3-prefix is set without --s3-bucket: " +
					"set --s3-bucket to use an s3 store",
				noStore: errNoStore.Error(),
				layout: `store directory "d" holds the layout "flat" and the configured layout ` +
					`is "registry": set --layout flat`,
				writable: "a url store without --url-write is read-only: set --url-write to write",
				tarLayout: `store tar file "t.tar": --tar takes the layout "modified-oci" or "flat": ` +
					"pass --layout",
				urlLayout: `store url "http://h/": --url takes the "flat" layout only and ` +
					`the configured layout is "registry": add --layout flat`,
			},
		},
		{
			flags: "src-",
			want: messages{
				twoLocations: "--src-dir and --src-tar are set: " +
					"set only one of --src-dir, --src-tar, --src-url, --src-s3-bucket and --src-ssh",
				urlWrite: "--src-url-write is set without --src-url: " +
					"--src-url-write writes to the file server of --src-url",
				stageDir: "--src-stage-dir is set without --src-url-write: " +
					"the stage directory serves --src-url-write only",
				s3Prefix: "--src-s3-prefix is set without --src-s3-bucket: " +
					"set --src-s3-bucket to use an s3 store",
				noStore: "no store: set --src-dir, --src-tar, --src-url, --src-s3-bucket or --src-ssh",
				layout: `store directory "d" holds the layout "flat" and the configured layout ` +
					`is "registry": set --src-layout flat`,
				writable: "a url store without --src-url-write is read-only: " +
					"set --src-url-write to write",
				tarLayout: `store tar file "t.tar": --src-tar takes the layout "modified-oci" or ` +
					`"flat": pass --src-layout`,
				urlLayout: `store url "http://h/": --src-url takes the "flat" layout only and ` +
					`the configured layout is "registry": add --src-layout flat`,
			},
		},
	} {
		t.Run(string(tc.flags), func(t *testing.T) {
			var got messages

			for _, c := range []struct {
				cfg StoreConfig
				dst *string
			}{
				{StoreConfig{Dir: "d", Tar: "t.tar", Layout: "registry"}, &got.twoLocations},
				{StoreConfig{Dir: "d", UrlWrite: true, Layout: "registry"}, &got.urlWrite},
				{StoreConfig{Dir: "d", StageDir: "s", Layout: "registry"}, &got.stageDir},
				{
					StoreConfig{Dir: "d", S3: S3Config{Prefix: "p"}, Layout: "registry"},
					&got.s3Prefix,
				},
				{StoreConfig{Layout: "registry"}, &got.noStore},
			} {
				if _, err := c.cfg.validate(tc.flags); err != nil {
					*c.dst = err.Error()
				}
			}

			store := openedStore{
				location: `store directory "d"`,
				layout:   "registry",
				flags:    tc.flags,
			}
			got.layout = store.layoutMismatch("flat").Error()

			err := StoreConfig{Url: "http://h/"}.checkWritable(tc.flags, "need", "write")
			if err != nil {
				got.writable = err.Error()
			}

			if _, err := openTarStore("t.tar", "registry", tc.flags); err != nil {
				got.tarLayout = err.Error()
			}

			if _, err := openUrlStore("http://h/", "registry", false, "", tc.flags); err != nil {
				got.urlLayout = err.Error()
			}

			if got != tc.want {
				t.Errorf("messages:\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}
