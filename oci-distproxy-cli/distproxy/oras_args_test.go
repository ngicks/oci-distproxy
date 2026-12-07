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
		name  string
		words []string
		args  []string
		want  []string
	}{
		{
			name:  "discover with options around the ref",
			words: []string{"discover"},
			args: []string{
				"--format", "json", "docker.io/busybox:1.37.0", "--artifact-type=application/x",
			},
			want: slices.Concat([]string{"discover"}, referrers, []string{
				"--format", "json", addr + "/docker.io/library/busybox:1.37.0",
				"--artifact-type=application/x",
			}),
		},
		{
			name:  "resolve of a host with a port",
			words: []string{"resolve"},
			args:  []string{"-l", "registry.corp:5000/team/app:v1"},
			want: slices.Concat([]string{"resolve"}, session, []string{
				"-l", addr + "/registry.corp_5000/team/app:v1",
			}),
		},
		{
			name:  "pull by digest with shorthand groups",
			words: []string{"pull"},
			args: []string{
				"-dk", "-oout", "docker.io/library/busybox@" + testDigest, "-o", "dir", "-H", "a: b",
			},
			want: slices.Concat([]string{"pull"}, session, []string{
				"-dk", "-oout", addr + "/docker.io/library/busybox@" + testDigest,
				"-o", "dir", "-H", "a: b",
			}),
		},
		{
			name:  "manifest fetch after --",
			words: []string{"manifest", "fetch"},
			args:  []string{"--pretty", "--", "docker.io/library/busybox:1.37.0"},
			want: slices.Concat([]string{"manifest", "fetch"}, session, []string{
				"--pretty", "--", addr + "/docker.io/library/busybox:1.37.0",
			}),
		},
		{
			name:  "attach keeps the files",
			words: []string{"attach"},
			args: []string{
				"--artifact-type", "application/x", "docker.io/library/busybox:1.37.0",
				"-a", "k=v", "sig.txt:text/plain", "-ak=w",
			},
			want: slices.Concat([]string{"attach"}, referrers, []string{
				"--artifact-type", "application/x", addr + "/docker.io/library/busybox:1.37.0",
				"-a", "k=v", "sig.txt:text/plain", "-ak=w",
			}),
		},
		{
			name:  "push with a tag list and a file after --",
			words: []string{"push"},
			args:  []string{"docker.io/team/app:v1,v2,v3", "--config", "c.json", "--", "-file"},
			want: slices.Concat([]string{"push"}, session, []string{
				addr + "/docker.io/team/app:v1,v2,v3", "--config", "c.json", "--", "-file",
			}),
		},
		{
			name:  "tag keeps the new tags",
			words: []string{"tag"},
			args:  []string{"--concurrency=2", "docker.io/library/busybox:1.37.0", "v2", "v3"},
			want: slices.Concat([]string{"tag"}, session, []string{
				"--concurrency=2", addr + "/docker.io/library/busybox:1.37.0", "v2", "v3",
			}),
		},
		{
			name:  "manifest push with options after the file",
			words: []string{"manifest", "push"},
			args: []string{
				"docker.io/team/app:v1", "manifest.json", "--media-type",
				"application/vnd.oci.image.manifest.v1+json",
			},
			want: slices.Concat([]string{"manifest", "push"}, referrers, []string{
				addr + "/docker.io/team/app:v1", "manifest.json", "--media-type",
				"application/vnd.oci.image.manifest.v1+json",
			}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, err := checkOrasStoreRun(tc.words, tc.args)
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
		words []string
		args  []string
		want  string
	}{
		{[]string{"blob", "fetch"}, []string{ref}, `unknown oras command "blob fetch"`},
		{[]string{"discover"}, []string{"--plain-http", ref}, "--plain-http is refused"},
		{[]string{"discover"}, []string{"--plain-http=false", ref}, "--plain-http is refused"},
		{
			[]string{"attach"},
			[]string{"--distribution-spec", "v1.1-referrers-tag", ref, "f"},
			"--distribution-spec is refused",
		},
		{[]string{"pull"}, []string{"--oci-layout", ref}, "--oci-layout is refused"},
		{[]string{"pull"}, []string{"--oci-layout-path=x", ref}, "--oci-layout-path is refused"},
		{[]string{"tag"}, []string{"--resolve", "a:1:b", ref, "v2"}, "--resolve is refused"},
		{[]string{"push"}, []string{"-uuser", ref, "f"}, "--username is refused"},
		{[]string{"push"}, []string{"-u=user", ref, "f"}, "--username is refused"},
		{[]string{"resolve"}, []string{"-dp", "x", ref}, "--password is refused"},
		{[]string{"resolve"}, []string{"--password-stdin", ref}, "--password-stdin is refused"},
		{
			[]string{"manifest", "fetch"},
			[]string{"--registry-config", "auth.json", ref},
			"--registry-config is refused",
		},
		{[]string{"discover"}, []string{"--bogus", ref}, `unknown option "--bogus"`},
		{[]string{"discover"}, []string{"-z", ref}, `unknown option -z in "-z"`},
		{[]string{"discover"}, []string{"--help", ref}, `unknown option "--help"`},
		{[]string{"resolve"}, []string{"--format", "json", ref}, `unknown option "--format"`},
		{[]string{"discover"}, []string{ref, "--format"}, "option --format needs a value"},
		{[]string{"pull"}, []string{ref, "-o"}, "option -o needs a value"},
		{[]string{"discover"}, []string{"--format", "json"}, "no image ref"},
		{[]string{"discover"}, []string{"busybox:1.37.0"}, "has no registry host"},
		{[]string{"tag"}, []string{"docker.io/x/y:v1,v2", "v3"}, "invalid image ref"},
	} {
		t.Run(strings.Join(slices.Concat(tc.words, tc.args), " "), func(t *testing.T) {
			_, err := checkOrasStoreRun(tc.words, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}
