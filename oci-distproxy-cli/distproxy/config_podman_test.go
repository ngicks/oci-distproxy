package distproxy

import (
	"testing"

	"github.com/ngicks/option/und"
)

func TestLoadConfigPodmanVerify(t *testing.T) {
	on := writeFile(t, "on.yaml", "podman:\n  verify: true\n")
	off := writeFile(t, "off.yaml", "podman:\n  bin: podman\n")

	flag := func(v bool) ConfigPartial {
		return ConfigPartial{Podman: und.Defined(PodmanConfigPartial{Verify: und.Defined(v)})}
	}

	env := func(v string) map[string]string {
		return map[string]string{"OCI_DISTPROXY_PODMAN_VERIFY": v}
	}

	for _, tc := range []struct {
		name  string
		path  string
		env   map[string]string
		flags ConfigPartial
		want  bool
	}{
		{"default", off, nil, ConfigPartial{}, false},
		{"file", on, nil, ConfigPartial{}, true},
		{"env over file", on, env("false"), ConfigPartial{}, false},
		{"env", off, env("1"), ConfigPartial{}, true},
		{"flag false over file", on, nil, flag(false), false},
		{"flag false over env", off, env("true"), flag(false), false},
		{"flag true", off, nil, flag(true), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, err := LoadConfig(LoadConfigOption{
				Path: tc.path, Flags: tc.flags, LookupEnv: lookupIn(tc.env),
			})
			if err != nil {
				t.Fatal(err)
			}

			if cfg.Podman.Verify != tc.want {
				t.Errorf("podman.verify = %t, want %t", cfg.Podman.Verify, tc.want)
			}
		})
	}
}
