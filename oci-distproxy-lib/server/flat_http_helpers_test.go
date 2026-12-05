package server_test

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	storagedriver "github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/httpdriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/driver/stageddriver"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/fileservertest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/server"
)

// flatOverHttp names the row of exportCases that stores the flat layout on
// a file server over HTTP. The directory a test passes is the directory the
// file server serves, so the tests that inspect the store files inspect
// what the file server holds. Each config gets a fresh empty stage
// directory, the way each run of the command does.
const flatOverHttp exportlayout.Layout = "flat-over-http"

// newStagedStore composes the staged driver on a file server over dir the
// way the command does for a writable flat store over HTTP.
func newStagedStore(
	t *testing.T,
	dir string,
	opts ...fileservertest.Option,
) (storagedriver.StorageDriver, *fileservertest.Server) {
	t.Helper()

	files := fileservertest.Start(t, dir, opts...)
	inner, _ := stagedOn(t, files)

	return inner, files
}

// stagedOn returns the staged driver on a new stage directory in front of
// files, and the stage directory.
func stagedOn(t *testing.T, files *fileservertest.Server) (storagedriver.StorageDriver, string) {
	t.Helper()

	stage := t.TempDir()

	return stageddriver.New(newDriver(t, stage), newHttpDriver(t, files, true)), stage
}

func newHttpDriver(t *testing.T, files *fileservertest.Server, write bool) *httpdriver.Driver {
	t.Helper()

	u, err := url.Parse(files.Url + "/")
	if err != nil {
		t.Fatal(err)
	}

	if write {
		return httpdriver.New(u, nil, httpdriver.WithWrite())
	}

	return httpdriver.New(u, nil)
}

// httpStore is a flat store on a file server and the stage directory of the
// server writing to it.
type httpStore struct {
	files *fileservertest.Server
	stage string
}

// newHttpStoreConfig returns the config of a server on a new stage
// directory that writes the flat layout to files.
func newHttpStoreConfig(
	t *testing.T,
	files *fileservertest.Server,
	writeOnce bool,
	opts ...exportlayout.Option,
) (server.Config, httpStore) {
	t.Helper()

	inner, stage := stagedOn(t, files)

	return newExportConfigOn(t, inner, exportlayout.Flat, writeOnce, opts...),
		httpStore{files: files, stage: stage}
}

var (
	poolFileRegexp = regexp.MustCompile(`^/(sha256_[0-9a-f]{64}|sha512_[0-9a-f]{128})$`)
	tempFileRegexp = regexp.MustCompile(`\.[A-Z2-7]{26}\.tmp$`)
)

// assertOnlyGetHeadPut checks that the file server saw nothing but GET,
// HEAD and PUT, that no upload in progress or temporary file reached it,
// and that every PUT wrote refset.json or a pool file.
func assertOnlyGetHeadPut(t *testing.T, reqs []fileservertest.Request) {
	t.Helper()

	for _, r := range reqs {
		switch r.Method {
		case "GET", "HEAD":
		case "PUT":
			if r.Path != "/refset.json" && !poolFileRegexp.MatchString(r.Path) {
				t.Errorf("PUT %s is neither refset.json nor a pool file", r.Path)
			}
		default:
			t.Errorf("%s %s reached the file server", r.Method, r.Path)
		}

		if strings.Contains(r.Path, ".uploads") || tempFileRegexp.MatchString(r.Path) {
			t.Errorf("%s %s names an upload or a temporary file", r.Method, r.Path)
		}
	}
}

// assertOnlyFlatFiles checks that dir holds refset.json and pool files and
// nothing else.
func assertOnlyFlatFiles(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		if e.Name() == "refset.json" && e.Type().IsRegular() {
			continue
		}

		if !e.Type().IsRegular() || !poolFileRegexp.MatchString("/"+e.Name()) {
			t.Errorf("file server directory holds %s", e.Name())
		}
	}
}

// countPuts counts the PUT requests per path.
func countPuts(reqs []fileservertest.Request) map[string]int {
	out := map[string]int{}

	for _, r := range reqs {
		if r.Method == "PUT" {
			out[r.Path]++
		}
	}

	return out
}

// stageFiles lists the regular files below the stage directory by
// slash-separated path.
func stageFiles(t *testing.T, stage string) []string {
	t.Helper()

	var out []string

	err := filepath.WalkDir(stage, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(stage, p)
		out = append(out, filepath.ToSlash(rel))

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(out)

	return out
}
