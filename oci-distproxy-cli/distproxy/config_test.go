package distproxy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ngicks/option/und"
)

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

// isolateUserConfigDir points os.UserConfigDir at an empty temp dir so that
// no test reads the real user config.
func isolateUserConfigDir(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("AppData", dir)

	return dir
}

func TestLoadConfigLayers(t *testing.T) {
	path := writeFile(t, "config.yaml", "store:\n  dir: /from/file\n")

	cfg, warnings, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_SERVE_READ_ONLY": "true",
			"OCI_DISTPROXY_STORE_LAYOUT":    "modified-oci",
		}),
		Flags: ConfigPartial{
			Store: und.Defined(StoreConfigPartial{Layout: und.Defined("flat")}),
			Serve: und.Defined(ServeConfigPartial{WriteOnce: und.Defined(false)}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	want := Config{
		Store: StoreConfig{
			Dir:    "/from/file",
			Layout: "flat",
		},
		Serve: ServeConfig{
			Addr:      "127.0.0.1:5000",
			ReadOnly:  true,
			WriteOnce: false,
		},
		Podman: PodmanConfig{
			Bin: "podman",
		},
		Copy: CopyConfig{
			Src:  StoreConfig{Layout: "registry"},
			Dest: StoreConfig{Layout: "registry"},
		},
		Skopeo: SkopeoConfig{
			Bin: "skopeo",
		},
		Oras: OrasConfig{
			Bin: "oras",
		},
		Ssh: SshConfig{
			Bin: "ssh",
		},
		Scp: ScpConfig{
			RemoteBin: "oci-distproxy",
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("cfg = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigHigherLayerWins(t *testing.T) {
	path := writeFile(t, "config.json", `{"serve": {"addr": "file:1", "read_only": true}}`)

	cfg, _, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_SERVE_ADDR":      "env:1",
			"OCI_DISTPROXY_SERVE_READ_ONLY": "false",
		}),
		Flags: ConfigPartial{
			Serve: und.Defined(ServeConfigPartial{Addr: und.Defined("flag:1")}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Serve.Addr != "flag:1" {
		t.Errorf("addr = %q, want flag:1", cfg.Serve.Addr)
	}

	if cfg.Serve.ReadOnly {
		t.Error("read_only = true, want false from the environment")
	}
}

func TestLoadConfigStoreEnv(t *testing.T) {
	path := writeFile(t, "config.yaml", "store:\n  dir: /from/file\n  layout: flat\n")

	cfg, _, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_DIR":       "/from/env",
			"OCI_DISTPROXY_STORE_TAR":       "/from/env.tar",
			"OCI_DISTPROXY_STORE_URL":       "http://from.env/",
			"OCI_DISTPROXY_STORE_URL_WRITE": "true",
			"OCI_DISTPROXY_STORE_STAGE_DIR": "/from/env/stage",
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	want := StoreConfig{
		Dir:      "/from/env",
		Tar:      "/from/env.tar",
		Url:      "http://from.env/",
		UrlWrite: true,
		StageDir: "/from/env/stage",
		Layout:   "flat",
	}
	if !reflect.DeepEqual(cfg.Store, want) {
		t.Errorf("store = %+v, want %+v", cfg.Store, want)
	}
}

func TestLoadConfigStoreFlagsOnly(t *testing.T) {
	path := writeFile(t, "config.yaml",
		"store:\n  tar: /from/file.tar\n  layout: flat\n  s3:\n    bucket: b\n"+
			"podman:\n  bin: /from/file/podman\n")

	cfg, _, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_DIR":       "/from/env",
			"OCI_DISTPROXY_STORE_URL_WRITE": "true",
			"OCI_DISTPROXY_SSH_BIN":         "/from/env/ssh",
		}),
		Flags: ConfigPartial{
			Store: und.Defined(StoreConfigPartial{Dir: und.Defined("/from/flag")}),
		},
		StoreFlagsOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if want := (StoreConfig{Dir: "/from/flag", Layout: "registry"}); !reflect.DeepEqual(
		cfg.Store, want,
	) {
		t.Errorf("store = %+v, want %+v", cfg.Store, want)
	}

	if cfg.Podman.Bin != "/from/file/podman" || cfg.Ssh.Bin != "/from/env/ssh" {
		t.Errorf("podman.bin = %q, ssh.bin = %q; want the file and the env",
			cfg.Podman.Bin, cfg.Ssh.Bin)
	}
}

func TestLoadConfigStagedDir(t *testing.T) {
	file := "staged:\n  dir: /from/file/staged\nstore:\n  dir: /from/file/store\n"

	for _, tc := range []struct {
		name string
		file string
		env  map[string]string
		want string
	}{
		{"file", file, nil, "/from/file/staged"},
		{
			"env over file", file,
			map[string]string{"OCI_DISTPROXY_STAGED_DIR": "/from/env/staged"}, "/from/env/staged",
		},
		{
			"empty env keeps file", file,
			map[string]string{"OCI_DISTPROXY_STAGED_DIR": ""}, "/from/file/staged",
		},
		{"neither", "store:\n  dir: /from/file/store\n", nil, ""},
	} {
		for _, storeFlagsOnly := range []bool{false, true} {
			t.Run(
				tc.name+" store flags only "+strconv.FormatBool(storeFlagsOnly),
				func(t *testing.T) {
					cfg, warnings, err := LoadConfig(LoadConfigOption{
						Path:           writeFile(t, "config.yaml", tc.file),
						LookupEnv:      lookupIn(tc.env),
						StoreFlagsOnly: storeFlagsOnly,
					})
					if err != nil || len(warnings) != 0 {
						t.Fatalf("LoadConfig = %v, %v", warnings, err)
					}

					if cfg.Staged.Dir != tc.want {
						t.Errorf("staged.dir = %q, want %q", cfg.Staged.Dir, tc.want)
					}
				},
			)
		}
	}
}

func TestLoadConfigUnknownKeyWarns(t *testing.T) {
	path := writeFile(
		t,
		"config.yaml",
		"nope: 1\nstore:\n  dir: /x\n  extra: 1\nstaged:\n  dir: /s\n  size: 1\n"+
			"serve:\n  dir: /old\n  bogus: 1\n"+
			"podman:\n  bin: /opt/podman\n  colour: 1\n"+
			"copy:\n  src:\n    dir: /src\n    odd: 1\n    s3:\n      zone: 1\n"+
			"  dest:\n    s3:\n      key: 1\n  remote: 1\n"+
			"skopeo:\n  bin: /opt/skopeo\n  flavour: 1\n"+
			"gpg:\n  keyring: 1\n  sign:\n    key: ABC\n    agent: 1\n"+
			"  verify:\n    keys: 1\n"+
			"oras:\n  bin: /opt/oras\n  cache: 1\n"+
			"ssh:\n  bin: /opt/ssh\n  port: 1\n"+
			"scp:\n  remote_bin: /opt/oci-distproxy\n  mode: 1\n",
	)

	cfg, warnings, err := LoadConfig(LoadConfigOption{Path: path, LookupEnv: lookupIn(nil)})
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Store.Dir != "/x" || cfg.Podman.Bin != "/opt/podman" {
		t.Errorf(
			"dir = %q, podman bin = %q, want /x and /opt/podman",
			cfg.Store.Dir,
			cfg.Podman.Bin,
		)
	}

	if cfg.Oras.Bin != "/opt/oras" {
		t.Errorf("oras bin = %q, want /opt/oras", cfg.Oras.Bin)
	}

	if cfg.Copy.Src.Dir != "/src" || cfg.Skopeo.Bin != "/opt/skopeo" {
		t.Errorf(
			"copy src dir = %q, skopeo bin = %q, want /src and /opt/skopeo",
			cfg.Copy.Src.Dir,
			cfg.Skopeo.Bin,
		)
	}

	for name, unknown := range map[string]map[string]any{
		"":             cfg.Unknown,
		"store":        cfg.Store.Unknown,
		"store.s3":     cfg.Store.S3.Unknown,
		"staged":       cfg.Staged.Unknown,
		"serve":        cfg.Serve.Unknown,
		"podman":       cfg.Podman.Unknown,
		"copy":         cfg.Copy.Unknown,
		"copy.src":     cfg.Copy.Src.Unknown,
		"copy.src.s3":  cfg.Copy.Src.S3.Unknown,
		"copy.dest":    cfg.Copy.Dest.Unknown,
		"copy.dest.s3": cfg.Copy.Dest.S3.Unknown,
		"skopeo":       cfg.Skopeo.Unknown,
		"gpg":          cfg.Gpg.Unknown,
		"gpg.sign":     cfg.Gpg.Sign.Unknown,
		"gpg.verify":   cfg.Gpg.Verify.Unknown,
		"oras":         cfg.Oras.Unknown,
		"ssh":          cfg.Ssh.Unknown,
		"scp":          cfg.Scp.Unknown,
	} {
		if unknown != nil {
			t.Errorf("resolved config carries unknown keys in %q: %v", name, unknown)
		}
	}

	var keys []string

	for _, w := range warnings {
		if !errors.Is(w, ErrUnknownKey) {
			t.Errorf("warning %v does not wrap ErrUnknownKey", w)
		}

		keys = append(keys, w.Error()[strings.LastIndex(w.Error(), " ")+1:])
	}

	// serve.dir moved to store.dir, so a config file written for the old
	// key gets a warning instead of a silently ignored store directory.
	want := []string{
		"nope", "store.extra", "staged.size", "serve.bogus", "serve.dir", "podman.colour",
		"copy.remote", "copy.src.odd", "copy.src.s3.zone", "copy.dest.s3.key", "skopeo.flavour",
		"gpg.keyring", "gpg.sign.agent", "gpg.verify.keys", "oras.cache", "ssh.port", "scp.mode",
	}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("warned keys = %v, want %v", keys, want)
	}
}

func TestLoadConfigMissingDefaultFile(t *testing.T) {
	isolateUserConfigDir(t)

	cfg, warnings, err := LoadConfig(LoadConfigOption{LookupEnv: lookupIn(nil)})
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Errorf("cfg = %+v, want %+v", cfg, DefaultConfig())
	}
}

func TestLoadConfigDefaultFile(t *testing.T) {
	dir := filepath.Join(isolateUserConfigDir(t), "oci-distproxy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"config.yaml": "store:\n  dir: /from/yaml\n",
		"config.json": `{"store": {"dir": "/from/json"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg, _, err := LoadConfig(LoadConfigOption{LookupEnv: lookupIn(nil)})
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Store.Dir != "/from/yaml" {
		t.Errorf("dir = %q, want /from/yaml", cfg.Store.Dir)
	}
}

func TestLoadConfigPathFromEnv(t *testing.T) {
	isolateUserConfigDir(t)

	path := writeFile(t, "distproxy.json", `{"store": {"dir": "/from/env/path"}}`)

	cfg, _, err := LoadConfig(
		LoadConfigOption{LookupEnv: lookupIn(map[string]string{"OCI_DISTPROXY_CONF": path})},
	)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Store.Dir != "/from/env/path" {
		t.Errorf("dir = %q, want /from/env/path", cfg.Store.Dir)
	}
}

func TestLoadConfigInvalidEnv(t *testing.T) {
	_, _, err := LoadConfig(LoadConfigOption{
		Path:      filepath.Join(t.TempDir(), "absent.json"),
		LookupEnv: lookupIn(map[string]string{"OCI_DISTPROXY_SERVE_WRITE_ONCE": "maybe"}),
	})
	if err == nil || !strings.Contains(err.Error(), "OCI_DISTPROXY_SERVE_WRITE_ONCE") {
		t.Errorf("err = %v, want one naming OCI_DISTPROXY_SERVE_WRITE_ONCE", err)
	}
}

func TestLoadConfigCopyLayers(t *testing.T) {
	path := writeFile(t, "config.yaml", `copy:
  src:
    dir: /from/file/src
  dest:
    dir: /from/file/dest
    layout: flat
skopeo:
  bin: /file/skopeo
`)

	cfg, warnings, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_COPY_SRC_LAYOUT":         "modified-oci",
			"OCI_DISTPROXY_COPY_DEST_S3_BUCKET":     "env-bucket",
			"OCI_DISTPROXY_COPY_DEST_REMOTE":        "true",
			"OCI_DISTPROXY_COPY_SRC_REMOTE":         "false",
			"OCI_DISTPROXY_SKOPEO_BIN":              "/env/skopeo",
			"OCI_DISTPROXY_ORAS_BIN":                "/env/oras",
			"OCI_DISTPROXY_COPY_DEST_S3_PATH_STYLE": "true",
		}),
		Flags: ConfigPartial{
			Copy: und.Defined(CopyConfigPartial{
				Src: und.Defined(StoreConfigPartial{Dir: und.Defined("/from/flag/src")}),
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	want := CopyConfig{
		Src: StoreConfig{Dir: "/from/flag/src", Layout: "modified-oci"},
		Dest: StoreConfig{
			Dir:    "/from/file/dest",
			Layout: "flat",
			S3:     S3Config{Bucket: "env-bucket", PathStyle: true},
		},
		DestRemote: true,
	}
	if !reflect.DeepEqual(cfg.Copy, want) {
		t.Errorf("copy = %+v, want %+v", cfg.Copy, want)
	}

	if cfg.Skopeo.Bin != "/env/skopeo" {
		t.Errorf("skopeo bin = %q, want /env/skopeo", cfg.Skopeo.Bin)
	}

	if cfg.Oras.Bin != "/env/oras" {
		t.Errorf("oras bin = %q, want /env/oras", cfg.Oras.Bin)
	}

	// The copy sides are sections of their own: the top-level store keeps
	// its defaults.
	if !reflect.DeepEqual(cfg.Store, DefaultConfig().Store) {
		t.Errorf("store = %+v, want %+v", cfg.Store, DefaultConfig().Store)
	}
}

func TestLoadConfigSshLayers(t *testing.T) {
	path := writeFile(t, "config.yaml", `store:
  ssh: file-host
ssh:
  bin: /file/ssh
scp:
  remote_bin: /file/oci-distproxy
copy:
  src:
    ssh: file-src:/srv/store
`)

	cfg, warnings, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_SSH":     "env-host:/srv/store",
			"OCI_DISTPROXY_SSH_BIN":       "/env/ssh",
			"OCI_DISTPROXY_COPY_DEST_SSH": "env-dest",
		}),
		Flags: ConfigPartial{
			Scp: und.Defined(ScpConfigPartial{RemoteBin: und.Defined("/flag/oci-distproxy")}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	for name, got := range map[string][2]string{
		"store.ssh":      {cfg.Store.Ssh, "env-host:/srv/store"},
		"copy.src.ssh":   {cfg.Copy.Src.Ssh, "file-src:/srv/store"},
		"copy.dest.ssh":  {cfg.Copy.Dest.Ssh, "env-dest"},
		"ssh.bin":        {cfg.Ssh.Bin, "/env/ssh"},
		"scp.remote_bin": {cfg.Scp.RemoteBin, "/flag/oci-distproxy"},
	} {
		if got[0] != got[1] {
			t.Errorf("%s = %q, want %q", name, got[0], got[1])
		}
	}
}

func TestLoadConfigGpgLayers(t *testing.T) {
	path := writeFile(t, "config.yaml", `gpg:
  sign:
    key: FROMFILE
    passphrase_file: /file/pass
  verify:
    key_file: /file/trusted.gpg
    fingerprints: [AAAA, BBBB]
`)

	for _, tc := range []struct {
		name  string
		env   map[string]string
		flags GpgConfigPartial
		want  GpgConfig
	}{
		{
			name: "file",
			want: GpgConfig{
				Sign: GpgSignConfig{Key: "FROMFILE", PassphraseFile: "/file/pass"},
				Verify: GpgVerifyConfig{
					KeyFile: "/file/trusted.gpg", Fingerprints: []string{"AAAA", "BBBB"},
				},
			},
		},
		{
			name: "environment",
			env: map[string]string{
				"OCI_DISTPROXY_GPG_SIGN_KEY":            "FROMENV",
				"OCI_DISTPROXY_GPG_VERIFY_KEY_FILE":     "/env/trusted.gpg",
				"OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS": " CCCC, ,DDDD ",
			},
			want: GpgConfig{
				Sign: GpgSignConfig{Key: "FROMENV", PassphraseFile: "/file/pass"},
				Verify: GpgVerifyConfig{
					KeyFile: "/env/trusted.gpg", Fingerprints: []string{"CCCC", "DDDD"},
				},
			},
		},
		{
			name: "flags",
			env: map[string]string{
				"OCI_DISTPROXY_GPG_SIGN_PASSPHRASE_FILE": "/env/pass",
				"OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS":  "CCCC",
			},
			flags: GpgConfigPartial{
				Sign: und.Defined(GpgSignConfigPartial{PassphraseFile: und.Defined("/flag/pass")}),
				Verify: und.Defined(GpgVerifyConfigPartial{
					Fingerprints: und.Defined([]string{"EEEE"}),
				}),
			},
			want: GpgConfig{
				Sign: GpgSignConfig{Key: "FROMFILE", PassphraseFile: "/flag/pass"},
				Verify: GpgVerifyConfig{
					KeyFile: "/file/trusted.gpg", Fingerprints: []string{"EEEE"},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, warnings, err := LoadConfig(LoadConfigOption{
				Path:      path,
				LookupEnv: lookupIn(tc.env),
				Flags:     ConfigPartial{Gpg: und.Defined(tc.flags)},
			})
			if err != nil {
				t.Fatal(err)
			}

			if len(warnings) != 0 {
				t.Errorf("warnings = %v, want none", warnings)
			}

			if !reflect.DeepEqual(cfg.Gpg, tc.want) {
				t.Errorf("gpg = %+v, want %+v", cfg.Gpg, tc.want)
			}
		})
	}
}

func TestLoadConfigEmptyFingerprintsRefused(t *testing.T) {
	path := writeFile(t, "config.yaml", "gpg:\n  verify:\n    fingerprints: [AAAA]\n")

	for _, v := range []string{"", ",", " ", " , "} {
		_, _, err := LoadConfig(LoadConfigOption{
			Path:      path,
			LookupEnv: lookupIn(map[string]string{"OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS": v}),
		})
		if err == nil || !strings.Contains(err.Error(), "OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS") ||
			!strings.Contains(err.Error(), "holds no item") {
			t.Errorf("env %q: err = %v, want the variable refused", v, err)
		}
	}

	for _, flag := range []und.Und[[]string]{
		und.Defined([]string{}),
		und.Defined([]string{"", ""}),
		und.Defined([]string{" "}),
		und.Null[[]string](),
	} {
		_, _, err := LoadConfig(LoadConfigOption{
			Path:      path,
			LookupEnv: lookupIn(nil),
			Flags: ConfigPartial{Gpg: und.Defined(GpgConfigPartial{
				Verify: und.Defined(GpgVerifyConfigPartial{Fingerprints: flag}),
			})},
		})
		if err == nil || !strings.Contains(err.Error(), "--fingerprint: the value names no") {
			t.Errorf("flag %v: err = %v, want the flag refused", flag, err)
		}
	}
}

func TestLoadConfigEmptyStoreLocationFlagRefused(t *testing.T) {
	for _, tc := range []struct {
		flags ConfigPartial
		want  string
	}{
		{ConfigPartial{Store: und.Defined(StoreConfigPartial{Dir: und.Defined("")})}, "--dir"},
		{ConfigPartial{Store: und.Defined(StoreConfigPartial{Tar: und.Defined("")})}, "--tar"},
		{ConfigPartial{Store: und.Defined(StoreConfigPartial{Url: und.Defined("")})}, "--url"},
		{ConfigPartial{Store: und.Defined(StoreConfigPartial{
			S3: und.Defined(S3ConfigPartial{Bucket: und.Defined("")}),
		})}, "--s3-bucket"},
		{ConfigPartial{Store: und.Defined(StoreConfigPartial{Ssh: und.Defined("")})}, "--ssh"},
		{ConfigPartial{Copy: und.Defined(CopyConfigPartial{
			Src: und.Defined(StoreConfigPartial{Dir: und.Defined("")}),
		})}, "--src-dir"},
		{ConfigPartial{Copy: und.Defined(CopyConfigPartial{
			Dest: und.Defined(StoreConfigPartial{Dir: und.Defined("")}),
		})}, "--dest-dir"},
	} {
		_, _, err := LoadConfig(LoadConfigOption{
			Path:      filepath.Join(t.TempDir(), "absent.yaml"),
			LookupEnv: lookupIn(nil),
			Flags:     tc.flags,
		})
		if err == nil || !strings.HasPrefix(err.Error(), tc.want+": the value is empty") {
			t.Errorf("%s \"\": err = %v, want the flag refused", tc.want, err)
		}
	}
}

func TestLoadConfigEmptyEnvKeepsFile(t *testing.T) {
	path := writeFile(
		t,
		"config.yaml",
		"store:\n  dir: /file/store\ncopy:\n  src:\n    dir: /file/src\n",
	)

	cfg, _, err := LoadConfig(LoadConfigOption{
		Path: path,
		LookupEnv: lookupIn(map[string]string{
			"OCI_DISTPROXY_STORE_DIR":    "",
			"OCI_DISTPROXY_COPY_SRC_DIR": "",
			"OCI_DISTPROXY_STORE_TAR":    "",
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Store.Dir != "/file/store" || cfg.Store.Tar != "" || cfg.Copy.Src.Dir != "/file/src" {
		t.Errorf("store = %+v, copy.src = %+v; want the directories of the file",
			cfg.Store, cfg.Copy.Src)
	}
}

func TestLoadConfigLowerFingerprintsKept(t *testing.T) {
	path := writeFile(t, "config.yaml", "gpg:\n  verify:\n    fingerprints: [AAAA]\n")

	// An unset variable and a flag that was not set take nothing away.
	cfg, _, err := LoadConfig(LoadConfigOption{
		Path:      path,
		LookupEnv: lookupIn(map[string]string{"OCI_DISTPROXY_GPG_VERIFY_KEY_FILE": "/env/k"}),
		Flags: ConfigPartial{Gpg: und.Defined(GpgConfigPartial{
			Verify: und.Defined(GpgVerifyConfigPartial{}),
		})},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := GpgVerifyConfig{KeyFile: "/env/k", Fingerprints: []string{"AAAA"}}
	if !reflect.DeepEqual(cfg.Gpg.Verify, want) {
		t.Errorf("verify = %+v, want %+v", cfg.Gpg.Verify, want)
	}
}
