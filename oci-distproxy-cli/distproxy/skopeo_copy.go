package distproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/distribution/reference"
)

// SkopeoCopyRun is one run of skopeo copy through SkopeoCopy.
type SkopeoCopyRun struct {
	// Refs are the images to copy, each by full name with an optional tag
	// or digest. A ref without tag and digest copies :latest.
	Refs []string
	// RefsFile names a file with one image ref per line, read beside Refs.
	// "-" reads Stdin. Blank lines and lines that start with # are skipped.
	RefsFile string
	// All copies every tag of the source store in place of Refs.
	All bool
	// Options are options of skopeo copy. They pass to every skopeo copy
	// run as they are, the copies of referrers included.
	Options []string
	// Stdin, Stdout and Stderr are the standard streams of skopeo. An
	// *os.File passes to skopeo as it is, so a terminal stays a terminal.
	// Stderr also receives the progress, the report and the warnings of the
	// wrapper and of the servers while skopeo writes to it, so a Stderr
	// that is no *os.File must be safe for concurrent use. A RefsFile of
	// "-" consumes Stdin, and skopeo then gets no standard input.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// SkopeoCopy copies images between the two sides of cfg.Copy with skopeo
// and returns the exit code of the run. The top-level cfg.Store is ignored.
//
// Each side is a store or a real remote registry. A source store is served
// read-only and a destination store writable, each by a Session on a random
// port of 127.0.0.1. Write-once of the destination follows
// cfg.Serve.WriteOnce. skopeo reaches a remote side by the ref itself, with
// its own credentials and TLS settings.
//
// Each ref needs its full name, such as docker.io/library/ubuntu:24.04. On
// a store side a registry host with a port is held under its alias, as
// hostalias.Alias names it. With run.All, SkopeoCopy copies every tag of the
// source store, which must have the flat or the modified-oci layout.
//
// Each image runs skopeo copy --all --preserve-digests, so every platform
// and every digest is kept and no layer is recompressed. A store side adds
// --src-tls-verify=false or --dest-tls-verify=false unless run.Options set
// that option. When the source is a store, every referrer of the image, of
// its child manifests and of its referrers is then copied by digest into
// the same repository of the destination. A remote source yields the images
// only.
//
// A ref that fails does not stop the run. SkopeoCopy reports each failed
// ref on run.Stderr and returns 1 when a ref failed and 0 otherwise.
//
// When ctx ends while skopeo runs, SkopeoCopy keeps serving and waits for
// skopeo: the interrupt of a terminal reaches skopeo as well, and skopeo
// handles it by itself. skopeo gets SIGTERM if it still runs
// skopeoTermGrace later, and SIGKILL skopeoKillGrace after that. No further
// ref starts, and the error wraps the cause of ctx. When ctx ends before the
// servers start, SkopeoCopy starts none. The end of ctx also ends a read
// of a RefsFile of "-".
//
// Any other error reports a failure of the wrapper, such as a refused
// command or a skopeo executable that is not found. A refused command starts
// nothing. A failure of the wrapper after the first copy started still
// reports the refs that ran on run.Stderr.
func SkopeoCopy(ctx context.Context, cfg Config, run SkopeoCopyRun) (exitCode int, err error) {
	return skopeoCopy(ctx, cfg, run, skopeoPlan{})
}

const (
	// skopeoTermGrace gives skopeo time to finish after an interrupt that
	// also reached skopeo, as Ctrl-C in a terminal does.
	skopeoTermGrace = 10 * time.Second
	// skopeoKillGrace gives skopeo time to stop after SIGTERM before
	// SIGKILL ends it.
	skopeoKillGrace = 10 * time.Second
)

// skopeoPlan is what tests vary of a skopeo copy run.
type skopeoPlan struct {
	// termGrace and killGrace replace skopeoTermGrace and skopeoKillGrace
	// when not zero.
	termGrace time.Duration
	killGrace time.Duration
}

func skopeoCopy(
	ctx context.Context,
	cfg Config,
	run SkopeoCopyRun,
	plan skopeoPlan,
) (exitCode int, err error) {
	stderr := run.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	src, dest, err := copySides(cfg)
	if err != nil {
		return 0, fmt.Errorf("skopeo copy: %w", err)
	}

	refs := run.Refs
	if run.RefsFile != "" {
		fileRefs, err := readRefsFile(ctx, run.RefsFile, run.Stdin)
		if err != nil {
			return 0, fmt.Errorf("skopeo copy: %w", err)
		}

		refs = append(slices.Clip(refs), fileRefs...)
	}

	images, err := checkCopy(src, run.All, refs)
	if err != nil {
		return 0, fmt.Errorf("skopeo copy: %w", err)
	}

	bin, err := lookSkopeo(cfg.Skopeo.Bin)
	if err != nil {
		return 0, err
	}

	// An interrupt that came while the refs were read must not start servers
	// that the run closes at once.
	if ctx.Err() != nil {
		return 0, fmt.Errorf("skopeo copy: %w", context.Cause(ctx))
	}

	// The source starts first: a writable directory store is created on
	// start, and a source that fails would leave it behind.
	for _, side := range []*copySide{&src, &dest} {
		if err := side.start(ctx, cfg, stderr); err != nil {
			return 0, fmt.Errorf("skopeo copy: %w", err)
		}

		defer func() {
			if cerr := side.close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("skopeo copy: %w", cerr))
			}
		}()
	}

	if run.All {
		var skipped int

		images, skipped, err = allImages(ctx, src.sess, stderr)
		if err != nil {
			return 0, fmt.Errorf("skopeo copy: %w", err)
		}

		if len(images) == 0 {
			reason := "holds no tag"
			if skipped > 0 {
				reason = "holds no repository whose name starts with a registry host"
			}

			_, _ = fmt.Fprintf(stderr,
				"skopeo copy: no image to copy: %s %s\n", src.sess.store.location, reason)

			return 0, nil
		}
	}

	stdin := run.Stdin
	if run.RefsFile == "-" {
		stdin = nil
	}

	c := skopeoCopier{
		src:  src,
		dest: dest,
		child: childProcess{
			name:      "skopeo",
			bin:       bin,
			stdin:     stdin,
			stdout:    run.Stdout,
			stderr:    run.Stderr,
			termGrace: cmp.Or(plan.termGrace, skopeoTermGrace),
			killGrace: cmp.Or(plan.killGrace, skopeoKillGrace),
		},
		options: run.Options,
		stderr:  stderr,
	}

	return c.copyAll(ctx, images)
}

// lookSkopeo resolves the skopeo executable before anything starts, so that
// a missing skopeo leaves no server behind.
func lookSkopeo(bin string) (string, error) {
	return lookBin("skopeo", bin, "--skopeo-bin, skopeo.bin or "+EnvPrefix+"SKOPEO_BIN")
}

// allImages returns an image for every tag of the store that sess serves. A
// repository whose name starts with no registry host is skipped with a
// warning, because its real name is unknown.
func allImages(
	ctx context.Context,
	sess *Session,
	stderr io.Writer,
) (images []copyImage, skipped int, err error) {
	tags, skippedRepos, err := storeTags(ctx, sess.Handler())
	if err != nil {
		return nil, 0, fmt.Errorf("list the tags of %s: %w", sess.store.location, err)
	}

	for _, repo := range skippedRepos {
		_, _ = fmt.Fprintf(
			stderr,
			"warning: skopeo copy: skip repository %q: its name starts with no registry host\n",
			repo,
		)
	}

	images = make([]copyImage, 0, len(tags))

	for _, t := range tags {
		named, err := reference.ParseNormalizedNamed(t.ref())
		if err != nil {
			return nil, 0, fmt.Errorf("%s: tag %s: %w", sess.store.location, t.ref(), err)
		}

		images = append(images, copyImage{given: t.ref(), named: named, stored: t.stored})
	}

	return images, len(skippedRepos), nil
}

// skopeoCopier runs skopeo copy for each image and its referrers.
type skopeoCopier struct {
	src, dest copySide
	// child holds everything of a skopeo run but its arguments.
	child   childProcess
	options []string
	stderr  io.Writer
}

// copyFailure is a ref that failed and why.
type copyFailure struct {
	ref   string
	cause string
}

func (c skopeoCopier) copyAll(ctx context.Context, images []copyImage) (int, error) {
	if c.src.remote {
		_, _ = fmt.Fprintln(c.stderr,
			"warning: skopeo copy: referrers are not copied from a remote source")
	}

	var (
		failures []copyFailure
		started  int
	)

	for i, img := range images {
		if ctx.Err() != nil {
			break
		}

		started++

		_, _ = fmt.Fprintf(c.stderr, "copy %d/%d %s\n", i+1, len(images), img.given)

		cause, err := c.copyOne(ctx, img)
		if err != nil {
			failures = append(failures, copyFailure{ref: img.given, cause: err.Error()})
			writeCopyReport(c.stderr, "skopeo copy", len(images), started, failures)

			return 0, err
		}

		if cause != "" {
			failures = append(failures, copyFailure{ref: img.given, cause: cause})
		}
	}

	writeCopyReport(c.stderr, "skopeo copy", len(images), started, failures)

	if ctx.Err() != nil {
		return 0, fmt.Errorf("skopeo copy: %w", context.Cause(ctx))
	}

	if len(failures) > 0 {
		return 1, nil
	}

	return 0, nil
}

// copyOne copies img and its referrers. It returns why the copy failed, or
// "" when it succeeded. The error reports a failure of the wrapper.
func (c skopeoCopier) copyOne(ctx context.Context, img copyImage) (cause string, err error) {
	code, err := c.skopeo(ctx, []string{"copy", "--all", "--preserve-digests"},
		c.src.imageAddr(img), c.dest.imageAddr(img))
	if err != nil {
		return "", err
	}

	if code != 0 {
		return fmt.Sprintf("skopeo exited with %d", code), nil
	}

	if c.src.remote {
		return "", nil
	}

	digests, err := storeReferrers(ctx, c.src.sess.Handler(), img.stored, img.walkRef())
	if err != nil {
		return fmt.Sprintf("list the referrers: %v", err), nil
	}

	for j, d := range digests {
		if ctx.Err() != nil {
			return fmt.Sprintf("interrupted before referrer %s", d), nil
		}

		_, _ = fmt.Fprintf(c.stderr, "  referrer %d/%d %s\n", j+1, len(digests), d)

		// --all copies a referrer that is an index with its children, which
		// the referrer walk leaves out of digests.
		code, err := c.skopeo(ctx, []string{"copy", "--all", "--preserve-digests"},
			c.src.digestAddr(img, d), c.dest.digestAddr(img, d))
		if err != nil {
			return "", err
		}

		if code != 0 {
			return fmt.Sprintf("referrer %s: skopeo exited with %d", d, code), nil
		}
	}

	return "", nil
}

// skopeo runs skopeo with copyArgs.
func (c skopeoCopier) skopeo(ctx context.Context, head []string, from, to string) (int, error) {
	child := c.child
	child.args = copyArgs(head, c.src, c.dest, c.options, from, to)

	return runChild(ctx, child)
}

// writeCopyReport writes one line per failed ref and a summary to w. command
// prefixes each line, such as "skopeo copy".
func writeCopyReport(w io.Writer, command string, total, started int, failures []copyFailure) {
	for _, f := range failures {
		_, _ = fmt.Fprintf(w, "%s: failed: %s: %s\n", command, f.ref, f.cause)
	}

	summary := fmt.Sprintf("%s: %d of %d images copied, %d failed",
		command, started-len(failures), total, len(failures))
	if started < total {
		summary += fmt.Sprintf(", %d not started", total-started)
	}

	_, _ = fmt.Fprintln(w, summary)
}
