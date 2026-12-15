package distproxy

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"

	for _, tc := range []struct {
		name     string
		version  string
		settings []debug.BuildSetting
		want     string
	}{
		{"module version", "v1.2.3", nil, "v1.2.3"},
		{
			"module version beside a revision", "v1.2.3",
			[]debug.BuildSetting{{Key: "vcs.revision", Value: revision}}, "v1.2.3",
		},
		{
			"clean revision", "(devel)",
			[]debug.BuildSetting{
				{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: "false"},
			},
			revision,
		},
		{
			"dirty revision", "(devel)",
			[]debug.BuildSetting{
				{Key: "vcs.modified", Value: "true"}, {Key: "vcs.revision", Value: revision},
			},
			revision + "+dirty",
		},
		{"no version", "", []debug.BuildSetting{{Key: "vcs.revision", Value: revision}}, revision},
		{"nothing", "(devel)", nil, "(devel)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &debug.BuildInfo{Main: debug.Module{Version: tc.version}, Settings: tc.settings}
			if got := buildVersion(info); got != tc.want {
				t.Errorf("buildVersion = %q, want %q", got, tc.want)
			}
		})
	}
}
