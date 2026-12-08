package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
)

// OrasCopyRun is one run of oras cp through OrasCopy.
type OrasCopyRun struct {
	// Refs are the images to copy, each by full name with a tag or a
	// digest.
	Refs []string
	// RefsFile names a file with one image ref per line, read beside Refs.
	// "-" reads Stdin. Blank lines and lines that start with # are skipped.
	RefsFile string
	// Options are options of oras cp. They pass to every oras cp run
	// unchanged.
	Options []string
	// Stdin is read for a RefsFile of "-". oras cp reads no standard input.
	Stdin io.Reader
	// Stdout and Stderr are the standard streams of oras. An *os.File
	// passes to oras as it is, so a terminal stays a terminal. Stderr also
	// receives the progress, the report and the warnings of the wrapper and
	// of the servers while oras writes to it, so a Stderr that is no
	// *os.File must be safe for concurrent use.
	Stdout io.Writer
	Stderr io.Writer
}

// OrasCopy copies images with their referrers between the two sides of
// cfg.Copy with oras cp and returns the exit code of the run. The top-level
// cfg.Store is ignored.
//
// Each side is a store or a real remote registry, as in SkopeoCopy. A source
// store is served read-only and a destination store writable, each by a
// Session on a random port of 127.0.0.1. Write-once of the destination
// follows cfg.Serve.WriteOnce. oras reaches a remote side by the ref itself,
// with its own credentials and TLS settings.
//
// Each ref needs its full name and a tag or a digest, such as
// docker.io/library/ubuntu:24.04. A ref without both is refused, because
// the destination would hold the image under no tag. The ref is normalised
// as podman reads it, so docker.io/ubuntu:24.04 names
// docker.io/library/ubuntu:24.04 on both sides. The source is named by the
// digest of the ref when it has one, and the destination by its tag when it
// has one.
//
// Each image runs oras cp -r, so the referrers of the image, of its child
// manifests and of its referrers are copied as well, from a remote source
// too. A store side adds --from-plain-http or --to-plain-http, and
// --from-distribution-spec or --to-distribution-spec v1.1-referrers-api.
// These follow run.Options, and oras takes the last value of a repeated
// option, so they win over a contrary option such as --recursive=false.
// OrasCopy does not read run.Options: an option of a newer oras passes, and
// so does an option that points oras away from a side, such as
// --to-oci-layout or --from-resolve.
//
// A ref that fails does not stop the run. OrasCopy reports each failed ref
// on run.Stderr and returns 1 when a ref failed and 0 otherwise.
//
// When ctx ends while oras runs, OrasCopy keeps serving and waits for oras,
// as OrasRunCommand does. No further ref starts, and the error wraps the
// cause of ctx. When ctx ends before the servers start, OrasCopy starts
// none. The end of ctx also ends a read of a RefsFile of "-".
//
// Any other error reports a failure of the wrapper, such as a refused
// ref or an oras executable that is not found. A refused command starts
// nothing. A failure of the wrapper after the first copy started still
// reports the refs that ran on run.Stderr.
func OrasCopy(ctx context.Context, cfg Config, run OrasCopyRun) (exitCode int, err error) {
	return orasCopy(ctx, cfg, run, orasPlan{})
}

func orasCopy(
	ctx context.Context,
	cfg Config,
	run OrasCopyRun,
	plan orasPlan,
) (exitCode int, err error) {
	stderr := run.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	src, dest, err := copySides(cfg)
	if err != nil {
		return 0, fmt.Errorf("oras cp: %w", err)
	}

	refs := run.Refs
	if run.RefsFile != "" {
		fileRefs, err := readRefsFile(ctx, run.RefsFile, run.Stdin)
		if err != nil {
			return 0, fmt.Errorf("oras cp: %w", err)
		}

		refs = append(slices.Clip(refs), fileRefs...)
	}

	images, err := orasCopyImages(refs)
	if err != nil {
		return 0, fmt.Errorf("oras cp: %w", err)
	}

	bin, err := lookOras(cfg.Oras.Bin)
	if err != nil {
		return 0, err
	}

	// An interrupt that came while the refs were read must not start servers
	// that the run closes at once.
	if ctx.Err() != nil {
		return 0, fmt.Errorf("oras cp: %w", context.Cause(ctx))
	}

	// The source starts first: a writable directory store is created on
	// start, and a source that fails would leave it behind.
	for _, side := range []*copySide{&src, &dest} {
		if err := side.start(ctx, cfg, stderr); err != nil {
			return 0, fmt.Errorf("oras cp: %w", err)
		}

		defer func() {
			if cerr := side.close(); cerr != nil {
				err = errors.Join(err, fmt.Errorf("oras cp: %w", cerr))
			}
		}()
	}

	c := orasCopier{
		src:     src,
		dest:    dest,
		child:   plan.child(bin, nil, run.Stdout, run.Stderr),
		options: run.Options,
		stderr:  stderr,
	}

	return c.copyAll(ctx, images)
}

// orasCopyCommand prefixes the messages of OrasCopy.
const orasCopyCommand = "oras cp"

// orasCopier runs oras cp for each image.
type orasCopier struct {
	src, dest copySide
	// child holds everything of an oras run but its arguments.
	child   childProcess
	options []string
	stderr  io.Writer
}

func (c orasCopier) copyAll(ctx context.Context, images []copyImage) (int, error) {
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

		child := c.child
		child.args = orasCopyArgs(c.src, c.dest, c.options, img)

		code, err := runChild(ctx, child)
		if err != nil {
			failures = append(failures, copyFailure{ref: img.given, cause: err.Error()})
			writeCopyReport(c.stderr, orasCopyCommand, len(images), started, failures)

			return 0, err
		}

		if code != 0 {
			failures = append(failures, copyFailure{
				ref: img.given, cause: "oras exited with " + strconv.Itoa(code),
			})
		}
	}

	writeCopyReport(c.stderr, orasCopyCommand, len(images), started, failures)

	if ctx.Err() != nil {
		return 0, fmt.Errorf("oras cp: %w", context.Cause(ctx))
	}

	if len(failures) > 0 {
		return 1, nil
	}

	return 0, nil
}

// orasCopyArgs returns the arguments of the oras cp of img: options, -r, the
// options of the store sides, and after -- the refs of both sides.
func orasCopyArgs(src, dest copySide, options []string, img copyImage) []string {
	args := slices.Concat([]string{"cp"}, options, []string{"-r"})

	for _, side := range []copySide{src, dest} {
		if !side.remote {
			prefix := orasSidePrefix(side)
			args = append(args,
				prefix+"plain-http", prefix+"distribution-spec", orasReferrersApi)
		}
	}

	return append(args,
		"--",
		orasCopyRef(src, img, img.srcSuffix()),
		orasCopyRef(dest, img, img.destSuffix()),
	)
}

// orasCopyRef returns the ref of img on side with suffix.
func orasCopyRef(side copySide, img copyImage, suffix string) string {
	if side.remote {
		return img.named.Name() + suffix
	}

	return side.sess.Addr() + "/" + img.stored + suffix
}

// orasSidePrefix returns the prefix of the oras cp options of side, with the
// leading dashes: --from- or --to-.
func orasSidePrefix(side copySide) string {
	if side.name == sourceSide {
		return "--from-"
	}

	return "--to-"
}

// orasCopyImages parses refs and refuses a ref without tag and digest.
// Every ref that is refused is named in the error.
func orasCopyImages(refs []string) ([]copyImage, error) {
	if len(refs) == 0 {
		return nil, errors.New(
			"no image ref: give image refs by full name with a tag or a digest, or a --refs-file",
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

		if r.bare() {
			errs = append(errs, fmt.Errorf(
				"image ref %q has no tag and no digest: give a tag or a digest, such as %s",
				ref, fullNameExample,
			))

			continue
		}

		images = append(images, newCopyImage(r))
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return images, nil
}
