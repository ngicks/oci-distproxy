package distproxy

import (
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/simplesigning"
)

func TestPodmanPullVerifyFake(t *testing.T) {
	tmp := isolateTempDir(t)
	bin, out := fakePodman(t)

	keyFile := filepath.Join(t.TempDir(), "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The relative key file resolves against the working directory.
	t.Chdir(filepath.Dir(keyFile))

	cfg := DefaultConfig()
	cfg.Store.Dir = multiHostStore(t)
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin
	cfg.Podman.Verify = true
	cfg.Gpg.Verify.KeyFile = "trusted.gpg"

	t.Setenv("CONTAINERS_POLICY_JSON", "/etc/user-policy.json")

	header := whileFakeRuns(t, out, signaturesHeader)

	code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
		Refs: []string{"docker.io/library/ubuntu:v1"}, Args: []string{"--all-tags=false"},
		Stderr: io.Discard,
	})
	if err != nil || code != 0 {
		t.Fatalf("PodmanPull --verify = %d, %v", code, err)
	}

	if got := <-header; got != "1" {
		t.Errorf("GET /v2/ while podman pull --verify runs: header %q, want 1", got)
	}

	policyPath := strings.TrimSpace(fakeRecord(t, out, "policyenv"))
	conf := strings.TrimPrefix(
		strings.SplitN(fakeRecord(t, out, "env"), "\n", 2)[0], "conf=",
	)

	if policyPath != filepath.Join(filepath.Dir(conf), "policy.json") {
		t.Errorf("CONTAINERS_POLICY_JSON = %q, want policy.json beside %s", policyPath, conf)
	}

	if got, want := fakeArgv(t, out), []string{
		"pull", "--signature-policy", policyPath, "docker.io/library/ubuntu:v1",
	}; !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}

	if got := fakeRecord(t, out, "policymode"); got != "-rw-------\n" {
		t.Errorf("mode of policy.json = %q, want -rw-------", got)
	}

	var got podmanPolicy
	if err := json.Unmarshal([]byte(fakeRecord(t, out, "policy")), &got); err != nil {
		t.Fatal(err)
	}

	want := podmanPolicy{
		Default: []policyRequirement{{Type: "reject"}},
		Transports: map[string]policyScopes{"docker": {"": {{
			Type: "signedBy", KeyType: "GPGKeys", KeyPath: keyFile,
		}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("policy.json = %+v, want %+v", got, want)
	}

	if dirs := podmanTempDirs(t, tmp); len(dirs) != 0 {
		t.Errorf("directories of the podman files after PodmanPull: %v", dirs)
	}

	t.Run("without verify", func(t *testing.T) {
		bin, out := fakePodman(t)

		cfg := cfg
		cfg.Podman.Bin = bin
		cfg.Podman.Verify = false

		header := whileFakeRuns(t, out, signaturesHeader)

		code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
			Refs: []string{"docker.io/library/ubuntu:v1"}, Stderr: io.Discard,
		})
		if err != nil || code != 0 {
			t.Fatalf("PodmanPull = %d, %v", code, err)
		}

		if got := <-header; got != "" {
			t.Errorf("GET /v2/ while podman pull runs: header %q, want none", got)
		}

		if got := fakeRecord(t, out, "policyenv"); got != "/etc/user-policy.json\n" {
			t.Errorf("CONTAINERS_POLICY_JSON = %q, want the inherited value", got)
		}

		if _, err := os.Stat(out + ".policy"); err == nil {
			t.Error("podman got a policy file without verify")
		}

		if got := fakeArgv(t, out); slices.Contains(got, "--signature-policy") {
			t.Errorf("argv without verify = %q, want no --signature-policy", got)
		}
	})

	t.Run("push and run ignore verify", func(t *testing.T) {
		t.Setenv("CONTAINERS_POLICY_JSON", "")

		_ = os.Unsetenv("CONTAINERS_POLICY_JSON")

		bin, out := fakePodman(t)

		cfg := cfg
		cfg.Podman.Bin = bin

		header := whileFakeRuns(t, out, signaturesHeader)

		stderr := &lockedBuffer{}

		code, err := RunPodman(
			t.Context(),
			cfg,
			PodmanRun{Args: []string{"pull", "x"}, Stderr: stderr},
		)
		if err != nil || code != 0 {
			t.Fatalf("RunPodman = %d, %v", code, err)
		}

		if got := stderr.String(); got != podmanVerifyIgnored+"\n" {
			t.Errorf("stderr of RunPodman = %q, want the warning line %q", got, podmanVerifyIgnored)
		}

		if got := fakeArgv(t, out); !slices.Equal(got, []string{"pull", "x"}) {
			t.Errorf("argv of RunPodman = %q, want the arguments as given", got)
		}

		if got := <-header; got != "" {
			t.Errorf("GET /v2/ while podman runs: header %q, want none", got)
		}

		if got := fakeRecord(t, out, "policyenv"); got != "<unset>\n" {
			t.Errorf("CONTAINERS_POLICY_JSON of RunPodman = %q, want unset", got)
		}

		code, err = PodmanPush(t.Context(), cfg, PodmanPushRun{
			Image: "docker.io/example/app:v1", Stderr: io.Discard,
		})
		if err != nil || code != 0 {
			t.Fatalf("PodmanPush = %d, %v", code, err)
		}

		if got := fakeRecord(t, out, "policyenv"); got != "<unset>\n" {
			t.Errorf("CONTAINERS_POLICY_JSON of PodmanPush = %q, want unset", got)
		}

		if got := fakeArgv(t, out); slices.Contains(got, "--signature-policy") {
			t.Errorf("argv of PodmanPush = %q, want no --signature-policy", got)
		}
	})

	t.Run("run without verify warns not", func(t *testing.T) {
		t.Setenv("FAKE_PODMAN_WAIT", "")

		bin, _ := fakePodman(t)

		cfg := cfg
		cfg.Podman.Bin = bin
		cfg.Podman.Verify = false

		stderr := &lockedBuffer{}

		code, err := RunPodman(
			t.Context(),
			cfg,
			PodmanRun{Args: []string{"version"}, Stderr: stderr},
		)
		if err != nil || code != 0 || stderr.String() != "" {
			t.Errorf("RunPodman = %d, %v, stderr %q; want 0, nil and no warning",
				code, err, stderr.String())
		}
	})
}

func TestPodmanPullVerifyBatches(t *testing.T) {
	bin, out := fakePodman(t)

	keyFile := filepath.Join(t.TempDir(), "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Store.Dir = taggedStore(t, "flat")
	cfg.Store.Layout = "flat"
	cfg.Podman.Bin = bin
	cfg.Podman.Verify = true
	cfg.Gpg.Verify.KeyFile = keyFile

	t.Setenv("CONTAINERS_POLICY_JSON", "/etc/user-policy.json")

	limit := pullBatchLimit{refs: 2, bytes: 1 << 20}

	for _, tc := range []struct {
		name string
		run  PodmanPullRun
		want [][]string
	}{
		{
			name: "all",
			run:  PodmanPullRun{All: true, Args: []string{"-q"}},
			want: [][]string{
				{"-q", "docker.io/library/a:v1", "docker.io/library/a:v2"},
				{"-q", "ghcr.io/o/b:x"},
			},
		},
		{
			name: "all-tags",
			run: PodmanPullRun{
				Refs: []string{"docker.io/a", "ghcr.io/o/b"}, Args: []string{"--all-tags", "-q"},
			},
			want: [][]string{
				{"-q", "docker.io/library/a:v1", "docker.io/library/a:v2"},
				{"-q", "ghcr.io/o/b:x"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(out + ".count")

			tc.run.Stderr = io.Discard

			code, err := podmanPull(t.Context(), cfg, tc.run, limit, 0)
			if err != nil || code != 0 {
				t.Fatalf("podmanPull --verify = %d, %v", code, err)
			}

			if n := fakeCalls(t, out); n != len(tc.want) {
				t.Fatalf("podman ran %d times, want %d", n, len(tc.want))
			}

			var policy string

			for i, want := range tc.want {
				n := strconv.Itoa(i + 1)

				env := strings.TrimSpace(fakeRecord(t, out, "policyenv."+n))
				if i == 0 {
					policy = env
				}

				if ok, _ := filepath.Match(
					podmanTempPattern,
					filepath.Base(filepath.Dir(env)),
				); !ok ||
					filepath.Base(env) != "policy.json" ||
					env != policy {
					t.Errorf("CONTAINERS_POLICY_JSON of run %s = %q, want policy.json "+
						"of the directory of the run, %q", n, env, policy)
				}

				want = slices.Concat([]string{"pull", "--signature-policy", policy}, want)
				if got := fakeArgvOf(t, out, "argv."+n); !slices.Equal(got, want) {
					t.Errorf("argv of run %s = %q, want %q", n, got, want)
				}
			}
		})
	}
}

func TestPodmanPullVerifyRefused(t *testing.T) {
	dir := t.TempDir()

	keyFile := filepath.Join(dir, "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	unreadable := filepath.Join(dir, "unreadable.gpg")
	if err := os.WriteFile(unreadable, []byte("keys"), 0o000); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		verify  GpgVerifyConfig
		options []string
		want    []string
	}{
		{
			"no key file", GpgVerifyConfig{}, nil,
			[]string{"--key-file", "gpg.verify.key_file", "OCI_DISTPROXY_GPG_VERIFY_KEY_FILE"},
		},
		{
			"missing key file", GpgVerifyConfig{KeyFile: filepath.Join(dir, "none")}, nil,
			[]string{"no such file", "--key-file"},
		},
		{"key file is a directory", GpgVerifyConfig{KeyFile: dir}, nil, []string{"not a regular file"}},
		{
			"fingerprints", GpgVerifyConfig{KeyFile: keyFile, Fingerprints: []string{"ABCD"}}, nil,
			[]string{
				"cannot pin fingerprints", "gpg.verify.fingerprints", "oci-distproxy gpg verify",
				"only the trusted keys",
			},
		},
		{
			"signature-policy", GpgVerifyConfig{KeyFile: keyFile},
			[]string{"--signature-policy", "/x.json"}, []string{"--signature-policy"},
		},
		{
			"signature-policy=", GpgVerifyConfig{KeyFile: keyFile},
			[]string{"-q", "--signature-policy=/x.json"}, []string{"--signature-policy"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := isolateTempDir(t)
			bin, out := fakePodman(t)

			cfg := DefaultConfig()
			cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
			cfg.Podman.Bin = bin
			cfg.Podman.Verify = true
			cfg.Gpg.Verify = tc.verify

			code, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
				Refs: []string{"docker.io/library/busybox:1.37.0"}, Args: tc.options,
			})
			if err == nil || code != 0 {
				t.Fatalf("PodmanPull = %d, %v; want a refusal", code, err)
			}

			for _, want := range append(tc.want, "--verify") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %v, want %q", err, want)
				}
			}

			assertNoPodmanRun(t, tmp, cfg.Store.Dir, out)
		})
	}

	t.Run("remote podman refused first", func(t *testing.T) {
		tmp := isolateTempDir(t)
		bin, out := fakePodman(t)
		t.Setenv("FAKE_PODMAN_INFO", "true")

		cfg := DefaultConfig()
		cfg.Store.Dir = filepath.Join(t.TempDir(), "store")
		cfg.Podman.Bin = bin
		cfg.Podman.Verify = true

		_, err := PodmanPull(t.Context(), cfg, PodmanPullRun{
			Refs: []string{"docker.io/library/busybox:1.37.0"},
		})
		if err == nil || !strings.Contains(err.Error(), "runs as a remote client") {
			t.Errorf("PodmanPull --verify with a remote podman = %v, want the remote refusal", err)
		}

		assertNoPodmanRun(t, tmp, cfg.Store.Dir, out)
	})

	if os.Geteuid() != 0 {
		t.Run("unreadable key file", func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Podman.Verify = true
			cfg.Gpg.Verify.KeyFile = unreadable

			if _, err := pullPolicy(cfg, nil); err == nil ||
				!strings.Contains(err.Error(), "permission denied") {
				t.Errorf("pullPolicy with an unreadable key file = %v, want a refusal", err)
			}
		})
	}
}

// signaturesHeader returns the header of the signatures extension on the
// response of GET /v2/ of the registry at addr, or the error. It takes no
// testing.T, so it runs in any goroutine.
func signaturesHeader(addr string) string {
	resp, err := testClient.Get("http://" + addr + "/v2/")
	if err != nil {
		return err.Error()
	}

	_ = resp.Body.Close()

	return resp.Header.Get(simplesigning.HeaderSupportsSignatures)
}
