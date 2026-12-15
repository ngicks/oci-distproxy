package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/exportlayout"
)

// PodmanPullRun is one run of podman pull through PodmanPull.
type PodmanPullRun struct {
	// Refs are the images to pull, each by full name with an optional tag
	// or digest. podman pulls a ref without tag and digest as :latest.
	Refs []string
	// All pulls every tag the store holds in place of Refs.
	All bool
	// Args are options of podman pull. They precede the refs on the command
	// line and pass to podman as they are, except --all-tags.
	Args []string
	// Stdout and Stderr are the standard streams of podman, as in PodmanRun.
	Stdout io.Writer
	Stderr io.Writer
	// UserCacheDir returns the user cache directory, which holds the staged
	// store when staged.dir is empty. It is os.UserCacheDir when nil.
	UserCacheDir func() (string, error)
}

// PodmanPull pulls images from the store of cfg into podman and returns the
// exit code of podman. It runs podman as RunPodman does, with a read-only
// session, so a pull never changes the store.
//
// Each ref needs its full name, such as docker.io/library/ubuntu:24.04.
// The registry hosts of the refs are redirected to the session beside the
// hosts of the store, so a ref the store lacks fails at the session. A ref
// names a registry host with a port as podman does, such as
// registry.corp:5000/team/app, and the store holds it under the alias
// registry.corp_5000 of hostalias.Alias. podman gets the real name.
//
// With run.All, PodmanPull pulls <repository>:<tag> for every tag of the
// store, which must have the flat or the modified-oci layout. A manifest
// without a tag is not pulled. A store without a tag runs no podman and
// returns 0.
//
// podman lists the tags for --all-tags at the original registry, which the
// generated registries.conf blocks. PodmanPull therefore takes --all-tags,
// -a and --all-tags=<boolean> out of run.Args. With --all-tags in effect it
// replaces each ref, a repository without tag and digest, by its tags in the
// store. Any other option passes through.
//
// With cfg.Podman.Verify, podman checks the signatures of every image it
// pulls. PodmanPull writes a policy.json beside the registries.conf. Every
// podman pull of the run gets the file by --signature-policy and by
// CONTAINERS_POLICY_JSON. The file replaces the policy of the user. The
// policy rejects every image without a signature of a key of
// cfg.Gpg.Verify.KeyFile. The session serves the signatures that gpg sign
// stored through the registry signatures extension. podman checks the
// manifest it pulls for its platform. The signature must name the ref given
// to podman. A pull by digest accepts a signature of any tag of the same
// repository. PodmanPull refuses verify without a key file. A policy cannot
// pin fingerprints. PodmanPull therefore refuses verify with configured
// fingerprints. PodmanPull also refuses verify with --signature-policy in
// run.Args. Without verify, podman keeps its own policy and the session does
// not announce the extension.
//
// Many refs run podman several times, each time with at most 500 refs and
// 64 KiB of arguments, so the command line stays below the limit of the
// system. The first run that fails
// returns its exit code and the rest do not run.
//
// A cfg without a store location pulls from the staged store of
// StagedStoreDir. A missing staged store is an error, because a pull never
// creates a store.
func PodmanPull(ctx context.Context, cfg Config, run PodmanPullRun) (exitCode int, err error) {
	return podmanPull(ctx, cfg, run, defaultPullBatchLimit, 0)
}

var defaultPullBatchLimit = pullBatchLimit{refs: pullBatchRefs, bytes: pullBatchBytes}

const (
	// pullBatchRefs and pullBatchBytes bound one podman pull. Linux takes
	// about 2 MiB of arguments and environment; the bounds leave room for a
	// large environment and for other systems.
	pullBatchRefs  = 500
	pullBatchBytes = 64 << 10
)

// pullBatchLimit bounds the refs of one podman pull.
type pullBatchLimit struct {
	refs  int
	bytes int
}

// podmanPull is PodmanPull with the bounds limit of one podman pull and the
// termGrace of podmanPlan.
func podmanPull(
	ctx context.Context,
	cfg Config,
	run PodmanPullRun,
	limit pullBatchLimit,
	termGrace time.Duration,
) (int, error) {
	options, allTags := takeAllTags(run.Args)

	var err error

	cfg.Store, _, err = cfg.Store.withStagedStore(cfg.Staged.Dir, run.UserCacheDir)
	if err != nil {
		return 0, fmt.Errorf("podman pull: %w", err)
	}

	refs, err := checkPull(cfg, run, allTags)
	if err != nil {
		return 0, fmt.Errorf("podman pull: %w", err)
	}

	var policy func() ([]byte, error)
	if cfg.Podman.Verify {
		policy = func() ([]byte, error) {
			p, err := pullPolicy(cfg, options)
			if err != nil {
				return nil, fmt.Errorf("podman pull: %w", err)
			}

			return p, nil
		}
	}

	hosts := make([]string, 0, len(refs))
	for _, r := range refs {
		hosts = append(hosts, r.host())
	}

	return runPodman(ctx, cfg, PodmanRun{Stdout: run.Stdout, Stderr: run.Stderr}, podmanPlan{
		readOnly:   true,
		extraHosts: hosts,
		policy:     policy,
		termGrace:  termGrace,
		args: func(_ string, files podmanFiles, sess *Session) ([][]string, error) {
			names, err := pullNames(ctx, sess, run.All, allTags, refs)
			if err != nil {
				return nil, fmt.Errorf("pull: %s: %w", sess.store.location, err)
			}

			if len(names) == 0 {
				if run.Stderr != nil {
					_, _ = fmt.Fprintf(run.Stderr,
						"podman pull: no image to pull: %s holds no tag\n", sess.store.location)
				}

				return nil, nil
			}

			return pullBatches(pullOptions(options, files), names, limit), nil
		},
	})
}

// pullOptions returns options with --signature-policy naming the policy of
// files in front, when files has one.
//
// containers/image versions before CONTAINERS_POLICY_JSON ignore the
// variable and load the policy of the user, which may accept every image.
// podman pull ranks --signature-policy above every other source of the
// policy. The variable stays as well, so the policy holds when podman
// ignores either source.
func pullOptions(options []string, files podmanFiles) []string {
	if files.policy == "" {
		return options
	}

	return slices.Concat([]string{"--signature-policy", files.policy}, options)
}

// checkPull refuses a pull that cannot work before anything starts, and
// returns the parsed refs.
func checkPull(cfg Config, run PodmanPullRun, allTags bool) ([]imageRef, error) {
	switch {
	case run.All && len(run.Refs) > 0:
		return nil, fmt.Errorf("--all takes no image ref, and %q are given", run.Refs)
	case !run.All && len(run.Refs) == 0:
		return nil, errors.New("no image ref: give image refs by full name, or --all")
	case run.All && allTags:
		return nil, errors.New("--all-tags with --all: --all pulls every tag already")
	}

	if layout := exportlayout.Layout(cfg.Store.Layout); run.All &&
		layout != exportlayout.Flat && layout != exportlayout.ModifiedOci {
		return nil, fmt.Errorf(
			"--all needs the store layout %q or %q, and the configured layout is %q",
			exportlayout.Flat, exportlayout.ModifiedOci, cfg.Store.Layout,
		)
	}

	refs, err := parseImageRefs(run.Refs)
	if err != nil {
		return nil, err
	}

	for _, r := range refs {
		if allTags && !r.bare() {
			return nil, fmt.Errorf(
				"--all-tags takes a repository without tag and digest, and %q has one", r.given,
			)
		}
	}

	return refs, nil
}

// pullNames returns the refs to pull from sess.
func pullNames(
	ctx context.Context,
	sess *Session,
	all, allTags bool,
	refs []imageRef,
) ([]string, error) {
	switch {
	case all:
		return storeTagRefs(ctx, sess.Handler())
	case allTags:
		return expandAllTags(ctx, sess.Handler(), refs)
	}

	names := make([]string, 0, len(refs))
	for _, r := range refs {
		names = append(names, r.given)
	}

	return names, nil
}

// takeAllTags takes the --all-tags options out of options. The last of them
// decides, as for podman. A value that is no boolean stays in rest, so
// podman reports it.
func takeAllTags(options []string) (rest []string, allTags bool) {
	rest = make([]string, 0, len(options))

	for _, o := range options {
		if o == "--all-tags" || o == "-a" {
			allTags = true
			continue
		}

		// podman parses the value with strconv.ParseBool, as pflag does.
		if v, ok := strings.CutPrefix(o, "--all-tags="); ok {
			if b, err := strconv.ParseBool(v); err == nil {
				allTags = b
				continue
			}
		}

		rest = append(rest, o)
	}

	return rest, allTags
}

// pullBatches splits refs into podman pull argument lists of pull, options
// and at most limit refs each. A ref longer than limit.bytes runs alone.
func pullBatches(options, refs []string, limit pullBatchLimit) [][]string {
	head := append([]string{"pull"}, options...)

	headSize := 0
	for _, a := range head {
		headSize += len(a) + 1
	}

	var (
		batches [][]string
		batch   []string
		size    = headSize
	)

	for _, ref := range refs {
		if len(batch) > 0 && (len(batch) >= limit.refs || size+len(ref)+1 > limit.bytes) {
			batches = append(batches, slices.Concat(head, batch))
			batch, size = nil, headSize
		}

		batch = append(batch, ref)
		size += len(ref) + 1
	}

	return append(batches, slices.Concat(head, batch))
}
