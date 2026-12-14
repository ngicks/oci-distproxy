package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

const gpgCommandKey = "0123456789ABCDEF0123456789ABCDEF01234567"

func TestGpgCommand(t *testing.T) {
	dir := gpgCommandStore(t)
	keyFile := filepath.Join(t.TempDir(), "trusted.gpg")

	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		args     []string
		exitCode int
		wantCode int
		// wantArgv holds the arguments of the last skopeo call by index. The
		// file arguments are left out.
		wantArgv map[int]string
		wantLen  int
	}{
		{
			name: "sign",
			args: []string{"sign", "--key", strings.ToLower(gpgCommandKey)},
			wantArgv: map[int]string{
				0: "standalone-sign", 2: "registry.corp:5000/team/app:v1", 3: gpgCommandKey, 4: "-o",
			},
			wantLen: 6,
		},
		{
			name:     "sign fails",
			args:     []string{"sign", "--key", gpgCommandKey},
			exitCode: 3,
			wantCode: 1,
		},
		{
			// The fake accepts the signature that the sign case stored.
			name: "verify with key file",
			args: []string{"verify", "--key-file", keyFile},
			wantArgv: map[int]string{
				0: "standalone-verify", 1: "--public-key-file", 2: keyFile,
				4: "registry.corp:5000/team/app:v1", 5: "any",
			},
			wantLen: 7,
		},
		{
			name:     "verify rejects",
			args:     []string{"verify", "--fingerprint", gpgCommandKey},
			exitCode: 1,
			wantCode: 1,
			wantArgv: map[int]string{0: "standalone-verify", 3: gpgCommandKey},
			wantLen:  5,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, argv := recordingSkopeo(t, tc.exitCode)

			err := executePodman(t, append(append([]string{"gpg"}, tc.args...),
				"--dir", dir, "--skopeo-bin", bin, "registry.corp:5000/team/app:v1")...)

			switch e, ok := errors.AsType[*cli.ExitCodeError](err); {
			case tc.wantCode == 0 && err != nil:
				t.Fatalf("gpg %s = %v, want nil", tc.args[0], err)
			case tc.wantCode != 0 && (!ok || e.Code != tc.wantCode || e.Err != nil):
				t.Fatalf(
					"gpg %s = %#v, want exit code %d and no error",
					tc.args[0],
					err,
					tc.wantCode,
				)
			}

			if tc.wantArgv == nil {
				return
			}

			got := readArgv(t, argv)
			if len(got) != tc.wantLen {
				t.Fatalf("argv = %q, want %d arguments", got, tc.wantLen)
			}

			for i, want := range tc.wantArgv {
				if got[i] != want {
					t.Errorf("argv = %q, want %q at %d", got, want, i)
				}
			}
		})
	}
}

func TestGpgCommandUsageErrors(t *testing.T) {
	const emptyFingerprint = "--fingerprint: the value names no fingerprint"

	bin, argv := recordingSkopeo(t, 0)
	dir := gpgCommandStore(t)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"sign", "--key-file", "x", "docker.io/x/y:1"}, "unknown flag: --key-file"},
		{[]string{"sign", "--fingerprint", gpgCommandKey}, "unknown flag: --fingerprint"},
		{[]string{"verify", "--key", gpgCommandKey}, "unknown flag: --key"},
		{[]string{"verify", "--passphrase-file", "x"}, "unknown flag: --passphrase-file"},
		{[]string{"sign", "docker.io/x/y:1"}, "no signing key"},
		{[]string{"sign", "--key", "0x1234", "docker.io/x/y:1"}, `--key: "0x1234"`},
		{[]string{"sign", "--key", gpgCommandKey}, "no image ref"},
		{
			[]string{"sign", "--key", gpgCommandKey, "--passphrase-file", "absent", "docker.io/x/y:1"},
			"--passphrase-file",
		},
		{[]string{"verify", "docker.io/x/y:1"}, "no trusted key"},
		{[]string{"verify", "--key-file", "absent", "docker.io/x/y:1"}, "--key-file"},
		{[]string{"verify", "--fingerprint", "abc,def", "docker.io/x/y:1"}, `--fingerprint: "abc"`},
		{[]string{"verify", "--fingerprint", gpgCommandKey, "ubuntu"}, "has no registry host"},
		{[]string{"verify", "--fingerprint", "", "docker.io/x/y:1"}, emptyFingerprint},
		{[]string{"verify", "--fingerprint", ",", "docker.io/x/y:1"}, emptyFingerprint},
		{[]string{"verify", "--fingerprint", " ", "docker.io/x/y:1"}, emptyFingerprint},
	} {
		err := executePodman(t, append(append([]string{"gpg"}, tc.args...),
			"--dir", dir, "--skopeo-bin", bin)...)

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.SkopeoWrapperFailure || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("gpg %q = %v, want exit code 125 and %q", tc.args, err, tc.want)
		}
	}

	if _, err := os.Stat(argv); err == nil {
		t.Error("skopeo ran for a refused command")
	}
}

func TestGpgCommandEmptyFingerprintEnv(t *testing.T) {
	bin, argv := recordingSkopeo(t, 0)
	dir := gpgCommandStore(t)

	for _, v := range []string{"", ",", " "} {
		t.Setenv("OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS", v)

		err := executePodman(t, "gpg", "verify", "--key-file", "x", "--dir", dir,
			"--skopeo-bin", bin, "docker.io/x/y:1")

		e, ok := errors.AsType[*cli.ExitCodeError](err)
		if !ok || e.Code != cli.SkopeoWrapperFailure ||
			!strings.Contains(err.Error(), "OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS") {
			t.Errorf("env %q: gpg verify = %v, want exit code 125 naming the variable", v, err)
		}

		// Every subcommand loads the config, so the variable fails the
		// subcommands that do not verify.
		if err := executePodman(t, "config"); err == nil ||
			!strings.Contains(err.Error(), "OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS") {
			t.Errorf("env %q: config = %v, want the variable refused", v, err)
		}
	}

	if _, err := os.Stat(argv); err == nil {
		t.Error("skopeo ran for a refused command")
	}
}

// TestGpgCommandKeepsPinnedFingerprints checks that the fingerprints of the
// config file narrow the key file when neither the environment nor the flags
// name fingerprints.
func TestGpgCommandKeepsPinnedFingerprints(t *testing.T) {
	bin, argv := recordingSkopeo(t, 0)
	dir := gpgCommandStore(t)
	tmp := t.TempDir()

	keyFile := filepath.Join(tmp, "trusted.gpg")
	if err := os.WriteFile(keyFile, []byte("keys"), 0o600); err != nil {
		t.Fatal(err)
	}

	config := filepath.Join(tmp, "config.yaml")
	if err := os.WriteFile(config, fmt.Appendf(nil,
		"gpg:\n  verify:\n    key_file: %s\n    fingerprints: [%s]\n", keyFile, gpgCommandKey,
	), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := executePodman(t, "gpg", "sign", "--key", gpgCommandKey, "--dir", dir,
		"--skopeo-bin", bin, "registry.corp:5000/team/app:v1"); err != nil {
		t.Fatalf("gpg sign = %v", err)
	}

	if err := executePodman(t, "--config", config, "gpg", "verify", "--dir", dir,
		"--skopeo-bin", bin, "registry.corp:5000/team/app:v1"); err != nil {
		t.Fatalf("gpg verify = %v", err)
	}

	got := readArgv(t, argv)
	if len(got) != 7 || got[0] != "standalone-verify" || got[2] != keyFile ||
		got[5] != gpgCommandKey {
		t.Errorf("argv = %q, want standalone-verify with %s and the pinned %s",
			got, keyFile, gpgCommandKey)
	}
}

// recordingSkopeo writes a skopeo that records the arguments of its last
// call to argv, writes a signature to the file after -o and exits with
// exitCode.
func recordingSkopeo(t *testing.T, exitCode int) (bin, argv string) {
	t.Helper()

	dir := t.TempDir()
	bin = filepath.Join(dir, "skopeo")
	argv = filepath.Join(dir, "argv")

	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\0' "$@" > %s
if [ "$5" = -o ]; then echo sig > "$6"; fi
exit %d
`, argv, exitCode)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return bin, argv
}

// gpgCommandStore returns a store directory that holds one image as
// registry.corp:5000/team/app:v1.
func gpgCommandStore(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "store")
	writeTestImage(t, dir)

	return dir
}

// writeTestImage writes one image as registry.corp:5000/team/app:v1 into the
// store directory dir of the registry layout.
func writeTestImage(t *testing.T, dir string) {
	t.Helper()

	cfg := distproxy.DefaultConfig()
	cfg.Store.Dir = dir

	sess, err := distproxy.StartSession(t.Context(), cfg, distproxy.SessionOption{})
	if err != nil {
		t.Fatal(err)
	}

	defer sess.Close()

	base := "http://" + sess.Addr() + "/v2/registry.corp_5000/team/app"
	config := []byte(
		`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`,
	)

	for _, blob := range [][]byte{config, []byte("layer")} {
		resp := gpgCommandSend(t, http.MethodPost, base+"/blobs/uploads/", "", nil)

		location, err := resp.Location()
		if err != nil {
			t.Fatal(err)
		}

		q := location.Query()
		q.Set("digest", sha256Digest(blob))
		location.RawQuery = q.Encode()

		gpgCommandSend(t, http.MethodPut, location.String(), "application/octet-stream", blob)
	}

	const mediaType = "application/vnd.oci.image.manifest.v1+json"

	manifest := fmt.Appendf(nil,
		`{"schemaVersion":2,"mediaType":%q,`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":5}]}`,
		mediaType, sha256Digest(config), len(config), sha256Digest([]byte("layer")),
	)
	gpgCommandSend(t, http.MethodPut, base+"/manifests/v1", mediaType, manifest)
}

func gpgCommandSend(t *testing.T, method, url, contentType string, body []byte) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusCreated {
		t.Fatalf("%s %s: status %d", method, url, resp.StatusCode)
	}

	return resp
}

func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
