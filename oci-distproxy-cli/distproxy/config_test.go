package distproxy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

func TestLoadConfigUnknownKeyWarns(t *testing.T) {
	path := writeFile(
		t,
		"config.yaml",
		"nope: 1\nstore:\n  dir: /x\n  extra: 1\nserve:\n  dir: /old\n  bogus: 1\n"+
			"podman:\n  bin: /opt/podman\n  colour: 1\n",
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

	if cfg.Unknown != nil || cfg.Store.Unknown != nil || cfg.Serve.Unknown != nil ||
		cfg.Podman.Unknown != nil {
		t.Errorf(
			"resolved config carries unknown keys: %v, %v, %v, %v",
			cfg.Unknown, cfg.Store.Unknown, cfg.Serve.Unknown, cfg.Podman.Unknown,
		)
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
	want := []string{"nope", "store.extra", "serve.bogus", "serve.dir", "podman.colour"}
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
