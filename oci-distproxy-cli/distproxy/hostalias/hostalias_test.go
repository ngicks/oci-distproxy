package hostalias

import (
	"strings"
	"testing"
)

func TestAliasRoundTrip(t *testing.T) {
	for host, alias := range map[string]string{
		"docker.io":            "docker.io",
		"ghcr.io":              "ghcr.io",
		"localhost":            "localhost",
		"registry.corp:5000":   "registry.corp_5000",
		"localhost:5000":       "localhost_5000",
		"myreg:5000":           "myreg_5000",
		"10.0.0.1:5000":        "10.0.0.1_5000",
		"10.0.0.1":             "10.0.0.1",
		"a-b--c.example:1":     "a-b--c.example_1",
		"registry.corp:65535":  "registry.corp_65535",
		"Registry.Corp:5000":   "registry.corp_5000",
		"EXAMPLE.COM":          "example.com",
		"xn--p1ai.example:443": "xn--p1ai.example_443",
	} {
		got, err := Alias(host)
		if err != nil || got != alias {
			t.Errorf("Alias(%q) = %q, %v; want %q", host, got, err, alias)
			continue
		}

		back, ok := Host(got)
		if want := strings.ToLower(host); !ok || back != want {
			t.Errorf("Host(%q) = %q, %t; want %q", got, back, ok, want)
		}
	}
}

func TestAliasRefuses(t *testing.T) {
	for host, want := range map[string]string{
		"[::1]:5000":          "IPv6",
		"[::1]":               "IPv6",
		"[fe80::1%eth0]:1":    "IPv6",
		"::1":                 "IPv6",
		"fe80::1:5000":        "IPv6",
		"":                    "invalid registry host",
		"registry.corp:":      "invalid registry host",
		"registry.corp:port":  "invalid registry host",
		"my_org.io":           "invalid registry host",
		"-docker.io":          "invalid registry host",
		"docker.io/library":   "invalid registry host",
		"registry.corp:0":     "invalid port",
		"registry.corp:0500":  "invalid port",
		"registry.corp:70000": "invalid port",
	} {
		got, err := Alias(host)
		if err == nil || !strings.Contains(err.Error(), want) ||
			!strings.Contains(err.Error(), `"`+host+`"`) {
			t.Errorf("Alias(%q) = %q, %v; want an error naming it with %q", host, got, err, want)
		}
	}
}

func TestHost(t *testing.T) {
	for component, want := range map[string]string{
		"docker.io":           "docker.io",
		"localhost":           "localhost",
		"10.0.0.1":            "10.0.0.1",
		"registry.corp_5000":  "registry.corp:5000",
		"registry.corp_1":     "registry.corp:1",
		"registry.corp_65535": "registry.corp:65535",
		"localhost_5000":      "localhost:5000",
		"10.0.0.1_5000":       "10.0.0.1:5000",
		"team_1":              "team:1",
	} {
		if got, ok := Host(component); !ok || got != want {
			t.Errorf("Host(%q) = %q, %t; want %q", component, got, ok, want)
		}
	}

	for _, component := range []string{
		"", "library", "registry", "my_org", "a_b_5000", "a_b.io",
		"registry.corp_05000", "registry.corp_0", "registry.corp_65536",
		"registry.corp_70000", "registry.corp__5000", "registry.corp_", "_5000",
		"registry.corp_50x0", "Registry.corp", "Registry.corp_5000", "registry.corp:5000",
		"a.b-_5000", "a__b.c", "x/y",
	} {
		if got, ok := Host(component); ok {
			t.Errorf("Host(%q) = %q, true; want no host", component, got)
		}
	}
}
