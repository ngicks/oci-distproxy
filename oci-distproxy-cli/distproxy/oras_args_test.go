package distproxy

import (
	"slices"
	"strings"
	"testing"
)

const testDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000001"

func TestOrasStoreArgs(t *testing.T) {
	const addr = "127.0.0.1:5000"

	session := []string{"--plain-http"}
	referrers := []string{"--plain-http", "--distribution-spec", "v1.1-referrers-api"}

	for _, tc := range []struct {
		name    string
		words   []string
		args    []string
		options []string
		want    []string
	}{
		{
			name:    "discover with options",
			words:   []string{"discover"},
			args:    []string{"docker.io/busybox:1.37.0"},
			options: []string{"--format", "json", "--artifact-type=application/x"},
			want: slices.Concat(
				[]string{"discover", "--format", "json", "--artifact-type=application/x"},
				referrers,
				[]string{"--", addr + "/docker.io/library/busybox:1.37.0"},
			),
		},
		{
			name:  "resolve of a host with a port",
			words: []string{"resolve"},
			args:  []string{"registry.corp:5000/team/app:v1"},
			want: slices.Concat([]string{"resolve"}, session, []string{
				"--", addr + "/registry.corp_5000/team/app:v1",
			}),
		},
		{
			name:    "pull by digest",
			words:   []string{"pull"},
			args:    []string{"docker.io/library/busybox@" + testDigest},
			options: []string{"-o", "dir"},
			want: slices.Concat([]string{"pull", "-o", "dir"}, session, []string{
				"--", addr + "/docker.io/library/busybox@" + testDigest,
			}),
		},
		{
			name:    "contrary options stay before the options of the session",
			words:   []string{"attach"},
			args:    []string{"docker.io/library/busybox:1.37.0", "sig.txt:text/plain"},
			options: []string{"--plain-http=false", "--distribution-spec", "v1.1-referrers-tag"},
			want: slices.Concat(
				[]string{
					"attach", "--plain-http=false", "--distribution-spec", "v1.1-referrers-tag",
				},
				referrers,
				[]string{"--", addr + "/docker.io/library/busybox:1.37.0", "sig.txt:text/plain"},
			),
		},
		{
			name:  "push with a tag list and a file that starts with -",
			words: []string{"push"},
			args:  []string{"docker.io/team/app:v1,v2,v3", "-notes.txt", "--"},
			want: slices.Concat([]string{"push"}, session, []string{
				"--", addr + "/docker.io/team/app:v1,v2,v3", "-notes.txt", "--",
			}),
		},
		{
			name:  "tag keeps the new tags",
			words: []string{"tag"},
			args:  []string{"docker.io/library/busybox:1.37.0", "v2", "v3"},
			want: slices.Concat([]string{"tag"}, session, []string{
				"--", addr + "/docker.io/library/busybox:1.37.0", "v2", "v3",
			}),
		},
		{
			name:    "manifest push",
			words:   []string{"manifest", "push"},
			args:    []string{"docker.io/team/app:v1", "manifest.json"},
			options: []string{"--media-type", "application/vnd.oci.image.manifest.v1+json"},
			want: slices.Concat(
				[]string{
					"manifest", "push", "--media-type", "application/vnd.oci.image.manifest.v1+json",
				},
				referrers,
				[]string{"--", addr + "/docker.io/team/app:v1", "manifest.json"},
			),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, err := checkOrasStoreRun(tc.words, tc.args, tc.options)
			if err != nil {
				t.Fatal(err)
			}

			if got := run.orasArgs(addr); !slices.Equal(got, tc.want) {
				t.Errorf("args =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func TestOrasStoreArgsRefused(t *testing.T) {
	ref := "docker.io/library/busybox:1.37.0"

	for _, tc := range []struct {
		words   []string
		args    []string
		options []string
		want    string
	}{
		{[]string{"blob", "fetch"}, []string{ref}, nil, `unknown oras command "blob fetch"`},
		{[]string{"discover"}, nil, []string{"--format", "json"}, "no image ref"},
		{[]string{"discover"}, []string{"busybox:1.37.0"}, nil, "has no registry host"},
		{[]string{"discover"}, []string{"--format"}, nil, "invalid image ref"},
		{[]string{"tag"}, []string{"docker.io/x/y:v1,v2", "v3"}, nil, "invalid image ref"},
	} {
		t.Run(strings.Join(slices.Concat(tc.words, tc.args, tc.options), " "), func(t *testing.T) {
			_, err := checkOrasStoreRun(tc.words, tc.args, tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}
