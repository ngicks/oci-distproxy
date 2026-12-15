package distproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// copySides returns the two sides of cfg.Copy, and refuses sides a copy
// cannot run with.
func copySides(cfg Config) (src, dest copySide, err error) {
	src = copySide{
		name: sourceSide, flag: "src",
		remote: cfg.Copy.SrcRemote, store: cfg.Copy.Src, readOnly: true,
	}
	dest = copySide{
		name: destinationSide, flag: "dest",
		remote: cfg.Copy.DestRemote, store: cfg.Copy.Dest,
	}

	if src.remote && dest.remote {
		return copySide{}, copySide{}, errors.New(
			"--src-remote and --dest-remote are both set: at least one side must be a store",
		)
	}

	for _, side := range []copySide{src, dest} {
		if err := side.check(); err != nil {
			return copySide{}, copySide{}, err
		}
	}

	if !dest.remote {
		if cfg.Serve.ReadOnly {
			return copySide{}, copySide{}, errors.New(
				"serve.read_only is set: the destination store must take writes",
			)
		}

		if err := dest.store.checkWritable(
			dest.storeFlags(), "the destination store must take writes", "copy to it",
		); err != nil {
			return copySide{}, copySide{}, fmt.Errorf("destination: %w", err)
		}
	}

	if !src.remote && !dest.remote && sameStore(src.store, dest.store) {
		return copySide{}, copySide{}, fmt.Errorf(
			"the source and the destination are the same store: %s",
			strings.Join(storeLocations(src.store, "src"), " "),
		)
	}

	return src, dest, nil
}

// check refuses a side that is both remote and a store, a side that is
// neither, and a store the store options do not describe.
func (s copySide) check() error {
	locations := storeLocations(s.store, s.flag)

	switch {
	case s.remote && len(locations) > 0:
		return fmt.Errorf(
			"the %s is remote with --%s-remote and has the store location %s: "+
				"a remote side takes no store",
			s.name, s.flag, strings.Join(locations, " and "),
		)
	case s.remote:
		return nil
	case len(locations) == 0:
		return fmt.Errorf(
			"no %s: set a store with --%s-dir, --%s-tar, --%s-url, --%s-s3-bucket or --%s-ssh, "+
				"or a remote registry with --%s-remote",
			s.name, s.flag, s.flag, s.flag, s.flag, s.flag, s.flag,
		)
	}

	if _, err := s.store.validate(s.storeFlags()); err != nil {
		return fmt.Errorf("%s store: %w", s.name, err)
	}

	return nil
}

// storeLocations returns the location flags of c that are set, each as
// --<flag>-<name>=<value>.
func storeLocations(c StoreConfig, flag string) []string {
	var set []string

	for _, l := range []struct{ name, value string }{
		{"dir", c.Dir}, {"tar", c.Tar}, {"url", redactUrlString(c.Url)}, {"s3-bucket", c.S3.Bucket},
		{"ssh", c.Ssh},
	} {
		if l.value != "" {
			set = append(set, fmt.Sprintf("--%s-%s=%s", flag, l.name, l.value))
		}
	}

	return set
}

// sameStore reports whether a and b locate the same store. A copy onto its
// own source would read what it writes.
func sameStore(a, b StoreConfig) bool {
	switch {
	case a.Dir != "" && b.Dir != "":
		return samePath(a.Dir, b.Dir)
	case a.Tar != "" && b.Tar != "":
		return samePath(a.Tar, b.Tar)
	case a.Url != "" && b.Url != "":
		return strings.TrimRight(a.Url, "/") == strings.TrimRight(b.Url, "/")
	case a.S3.Bucket != "" && b.S3.Bucket != "":
		return a.S3.Bucket == b.S3.Bucket &&
			strings.Trim(a.S3.Prefix, "/") == strings.Trim(b.S3.Prefix, "/") &&
			strings.TrimRight(a.S3.Endpoint, "/") == strings.TrimRight(b.S3.Endpoint, "/")
	case a.Ssh != "" && b.Ssh != "":
		return sameSshStore(a.Ssh, b.Ssh)
	}

	return false
}

// sameSshStore compares two <host>[:<dir>] locations as far as this node can
// tell without a connection: the host exactly and the cleaned dir. Only the
// far node resolves an alias of the host, a relative dir or a symlink, so
// such a pair compares different.
func sameSshStore(a, b string) bool {
	hostA, dirA, _ := strings.Cut(a, ":")
	hostB, dirB, _ := strings.Cut(b, ":")

	return hostA == hostB && cleanFarDir(dirA) == cleanFarDir(dirB)
}

// cleanFarDir cleans a dir of an --ssh location with the slash of the far
// node. The empty dir names the staged store and stays empty.
func cleanFarDir(dir string) string {
	if dir == "" {
		return ""
	}

	return path.Clean(dir)
}

// samePath compares the resolved forms of a and b, so that two paths to one
// directory through a symlink compare equal.
func samePath(a, b string) bool {
	resolvedA, errA := resolvePath(a)
	resolvedB, errB := resolvePath(b)

	return errA == nil && errB == nil && resolvedA == resolvedB
}

// resolvePath returns the absolute form of p with every symlink resolved. A
// path that does not exist yet, such as a destination store created on
// start, has no symlink to resolve and gives its cleaned absolute form.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return abs, nil
	}

	return resolved, err
}

// readRefsFile reads one image ref per line from the file name, or from
// stdin when name is "-". Blank lines and lines that start with # are
// skipped. The read of stdin ends with an error when ctx ends.
func readRefsFile(ctx context.Context, name string, stdin io.Reader) ([]string, error) {
	if name == "-" {
		if stdin == nil {
			return nil, errors.New("--refs-file -: no standard input")
		}

		refs, err := readRefsStdin(ctx, stdin)
		if err != nil {
			return nil, fmt.Errorf("--refs-file -: %w", err)
		}

		return refs, nil
	}

	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("--refs-file: %w", err)
	}
	defer f.Close()

	refs, err := parseRefsList(f)
	if err != nil {
		return nil, fmt.Errorf("--refs-file %s: %w", name, err)
	}

	return refs, nil
}

// readRefsStdin parses stdin until EOF or until ctx ends.
//
// A blocked read of stdin cannot be cancelled, so the read runs in its own
// goroutine, which an ended ctx leaves behind until the read returns. The
// caller then fails and passes stdin on to nothing, so the goroutine is the
// last reader of stdin. errgroup does not fit, because its Wait would block
// on that read too.
func readRefsStdin(ctx context.Context, stdin io.Reader) ([]string, error) {
	type result struct {
		refs []string
		err  error
	}

	done := make(chan result, 1)

	go func() {
		refs, err := parseRefsList(stdin)
		done <- result{refs: refs, err: err}
	}()

	select {
	case r := <-done:
		return r.refs, r.err
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func parseRefsList(r io.Reader) ([]string, error) {
	var refs []string

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		refs = append(refs, line)
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return refs, nil
}

// checkCopy refuses a combination of refs and --all a copy cannot run with,
// and parses every ref. Every ref that does not parse is named in the error.
func checkCopy(src copySide, all bool, refs []string) ([]copyImage, error) {
	switch {
	case all && len(refs) > 0:
		return nil, fmt.Errorf("--all takes no image ref, and %q are given", refs)
	case !all && len(refs) == 0:
		return nil, errors.New(
			"no image ref: give image refs by full name, a --refs-file, or --all",
		)
	case all && src.remote:
		return nil, errors.New("--all needs a source store: a remote source lists no images")
	}

	if layout := exportlayout.Layout(src.store.Layout); all &&
		layout != exportlayout.Flat && layout != exportlayout.ModifiedOci {
		return nil, fmt.Errorf(
			"--all needs the source store layout %q or %q, and the configured layout is %q: set %s",
			exportlayout.Flat, exportlayout.ModifiedOci, src.store.Layout,
			src.storeFlags().flag("layout"),
		)
	}

	var (
		images []copyImage
		errs   []error
	)

	for _, ref := range refs {
		r, err := parseImageRef(ref)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		images = append(images, newCopyImage(r))
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return images, nil
}

// copyArgs returns the arguments of one skopeo copy: head, the TLS options
// of the store sides, options, from and to. A store serves plain http, so
// each store side turns TLS verification off unless options set it.
func copyArgs(head []string, src, dest copySide, options []string, from, to string) []string {
	args := slices.Clone(head)

	for _, side := range []copySide{src, dest} {
		if !side.remote && !hasOption(options, side.tlsOption()) {
			args = append(args, side.tlsOption()+"=false")
		}
	}

	return slices.Concat(args, options, []string{from, to})
}

// hasOption reports whether options set the option name, alone or as
// name=value.
func hasOption(options []string, name string) bool {
	return slices.ContainsFunc(options, func(o string) bool {
		return o == name || strings.HasPrefix(o, name+"=")
	})
}

// redactUrlString is redactUrl for a url not parsed yet. An invalid url
// gives a placeholder, because its text may hold credentials.
func redactUrlString(raw string) string {
	if raw == "" {
		return ""
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid url>"
	}

	return redactUrl(u)
}
