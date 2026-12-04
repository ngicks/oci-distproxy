package distproxy

import (
	"archive/tar"
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeTar(t *testing.T) {
	for _, tc := range []struct {
		layout string
		prefix string
	}{
		{layout: "flat", prefix: "./"},
		{layout: "flat"},
		{layout: "modified-oci", prefix: "./"},
		{layout: "modified-oci"},
	} {
		t.Run(tc.layout+" prefix "+tc.prefix, func(t *testing.T) {
			archive := tarStore(t, pushedStore(t, tc.layout), tc.prefix)

			cfg := DefaultConfig()
			cfg.Store.Tar = archive
			cfg.Store.Layout = tc.layout

			baseUrl, stop := startServe(t, cfg)

			for _, ref := range []string{"v1", digest(testManifest())} {
				resp, body := send(
					t,
					http.MethodGet,
					baseUrl+"/v2/"+testRepo+"/manifests/"+ref,
					"",
					nil,
				)
				if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testManifest()) {
					t.Errorf("GET manifest %s: status %d, body %s", ref, resp.StatusCode, body)
				}
			}

			blobUrl := baseUrl + "/v2/" + testRepo + "/blobs/" + digest(testLayer)

			resp, body := send(t, http.MethodGet, blobUrl, "", nil)
			if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testLayer) {
				t.Errorf("GET blob: status %d, body %q", resp.StatusCode, body)
			}

			resp, body = sendRange(t, blobUrl, "bytes=2-")
			if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, testLayer[2:]) {
				t.Errorf("GET blob bytes=2-: status %d, body %q", resp.StatusCode, body)
			}

			resp, body = send(t, http.MethodGet, baseUrl+"/v2/"+testRepo+"/tags/list", "", nil)
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"v1"`) {
				t.Errorf("GET tags list: status %d, body %s", resp.StatusCode, body)
			}

			assertNoWrites(t, baseUrl)

			if err := stop(); err != nil {
				t.Errorf("Serve after cancel: %v", err)
			}
		})
	}
}

func TestServeTarInvalid(t *testing.T) {
	flatTar := tarStore(t, pushedStore(t, "flat"), "./")

	for _, tc := range []struct {
		name    string
		store   StoreConfig
		wantErr []string
	}{
		{
			name:    "mismatch",
			store:   StoreConfig{Tar: flatTar, Layout: "modified-oci"},
			wantErr: []string{`"flat"`, `"modified-oci"`, flatTar},
		},
		{
			name:    "registry layout",
			store:   StoreConfig{Tar: flatTar, Layout: "registry"},
			wantErr: []string{"--tar", "--layout", flatTar},
		},
		{
			name:    "missing file",
			store:   StoreConfig{Tar: flatTar + ".absent", Layout: "flat"},
			wantErr: []string{"open store tar file", flatTar + ".absent"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Store = tc.store
			cfg.Serve.Addr = "127.0.0.1:0"

			err := Serve(testDeadline(t), cfg, io.Discard)
			if err == nil {
				t.Fatal("Serve = nil, want an error")
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
		})
	}
}

// tarStore packs the store directory dir into a tar file whose root is the
// store root, the way tar -C dir -cf <file> . does with prefix "./". It
// writes a header for every directory and keeps .uploads.
func tarStore(t *testing.T, dir, prefix string) string {
	t.Helper()

	name := filepath.Join(t.TempDir(), "store.tar")

	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	tw := tar.NewWriter(f)

	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		fi, err := d.Info()
		if err != nil {
			return err
		}

		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return err
		}

		hdr.Name = prefix + filepath.ToSlash(rel)
		if d.IsDir() {
			hdr.Name += "/"
		}

		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		_, err = tw.Write(b)

		return err
	})
	if err != nil {
		t.Fatalf("tar %s: %v", dir, err)
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	return name
}
