package distproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// PodmanPushRun is one run of podman push through PodmanPush.
type PodmanPushRun struct {
	// Image is the local image to push, by full name with an optional tag.
	// podman pushes an image without tag as :latest.
	Image string
	// Args are options of podman push. They pass to podman as they are,
	// before Image and the destination. podman push takes at most two
	// positional arguments and reads the last one as the destination. A
	// positional argument in Args therefore cannot replace the destination.
	Args []string
	// Stdout and Stderr are the standard streams of podman, as in PodmanRun.
	Stdout io.Writer
	Stderr io.Writer
	// UserCacheDir returns the user cache directory, which holds the staged
	// store when staged.dir is empty. It is os.UserCacheDir when nil.
	UserCacheDir func() (string, error)
}

// PodmanPush pushes a local image of podman into the store of cfg and
// returns the exit code of podman. It runs podman as RunPodman does, with a
// writable session.
//
// The destination is always the store, under the name of run.Image as
// podman reads it: docker.io/app becomes docker.io/library/app, so a later
// pull of the same name finds it. A registry host with a port goes into the
// store under its alias: registry.corp:5000/app becomes
// registry.corp_5000/app, as hostalias.Alias names it. The push goes to the
// session address directly and never reaches a real registry.
//
// Without --compression-format and --compression-level in run.Args,
// PodmanPush adds --compression-format zstd:chunked --compression-level 20.
// Either option of the user turns both defaults off. podman then keeps its
// own default for the other one. Recompressed layers change the digests of
// the layers and of the manifest.
//
// PodmanPush adds --remove-signatures to every push. A --remove-signatures
// option in run.Args, with or without a boolean value, turns the default
// off.
//
// A store that takes no write is refused before anything starts: a config
// with serve.read_only, a tar store, and a url store without url_write.
//
// A cfg without a store location pushes into the staged store of
// StagedStoreDir, which is created when missing. A missing podman and a
// remote podman leave no staged store behind.
func PodmanPush(ctx context.Context, cfg Config, run PodmanPushRun) (exitCode int, err error) {
	return podmanPush(ctx, cfg, run, 0)
}

// podmanPush is PodmanPush with the termGrace of podmanPlan.
func podmanPush(
	ctx context.Context,
	cfg Config,
	run PodmanPushRun,
	termGrace time.Duration,
) (exitCode int, err error) {
	var staged bool

	cfg.Store, staged, err = cfg.Store.withStagedStore(cfg.Staged.Dir, run.UserCacheDir)
	if err != nil {
		return 0, fmt.Errorf("podman push: %w", err)
	}

	image, err := checkPush(cfg, run)
	if err != nil {
		return 0, fmt.Errorf("podman push: %w", err)
	}

	plan := podmanPlan{
		args: func(addr string, _ podmanFiles, _ *Session) ([][]string, error) {
			return [][]string{pushArgs(addr, image, run.Args)}, nil
		},
		termGrace: termGrace,
	}

	// A push that podman refuses to run leaves no staged store behind.
	if staged {
		plan.prepare = func() error {
			if err := createStagedStore(cfg.Store.Dir); err != nil {
				return fmt.Errorf("podman push: %w", err)
			}

			return nil
		}
	}

	return runPodman(ctx, cfg, PodmanRun{Stdout: run.Stdout, Stderr: run.Stderr}, plan)
}

// pushCompressionDefaults keep layers small and let podman pull them in
// parts. podman 6 gives the same zstd:chunked output for every level from
// 10 up.
var pushCompressionDefaults = []string{
	"--compression-format", "zstd:chunked", "--compression-level", "20",
}

// checkPush refuses a push that cannot work before anything starts, and
// returns the parsed image.
func checkPush(cfg Config, run PodmanPushRun) (imageRef, error) {
	if _, err := cfg.Store.validate(""); err != nil {
		return imageRef{}, err
	}

	if cfg.Serve.ReadOnly {
		return imageRef{}, errors.New(
			"serve.read_only is set: a push needs a store that takes writes",
		)
	}

	if err := cfg.Store.checkWritable(
		"", "a push needs a store that takes writes", "push to it",
	); err != nil {
		return imageRef{}, err
	}

	image, err := parseImageRef(run.Image)
	if err != nil {
		return imageRef{}, err
	}

	// The tag names the destination in the store, and a digest names none.
	if strings.Contains(run.Image, "@") {
		return imageRef{}, fmt.Errorf(
			"image ref %q has a digest: give the image as <name>:<tag>", run.Image,
		)
	}

	return image, nil
}

// pushArgs returns the podman push arguments for image. The defaults come
// before the options of the user, so an option of the user wins in any case.
func pushArgs(addr string, image imageRef, options []string) []string {
	var defaults []string
	if !slices.ContainsFunc(options, isCompressionOption) {
		defaults = pushCompressionDefaults
	}

	// podman keeps the signatures of an image that it pulled with a
	// signature check. podman refuses a push that changes the compression of
	// a layer of such an image. The change would invalidate the signatures.
	// The store keeps its own signatures as referrers of the stored
	// manifests. The copies in podman are not needed.
	if !slices.ContainsFunc(options, isRemoveSignaturesOption) {
		defaults = slices.Concat([]string{"--remove-signatures"}, defaults)
	}

	return slices.Concat(
		[]string{"push"},
		defaults,
		options,
		[]string{image.given, "docker://" + addr + "/" + image.storedString()},
	)
}

// isRemoveSignaturesOption reports whether option is --remove-signatures,
// with or without a boolean value.
func isRemoveSignaturesOption(option string) bool {
	return option == "--remove-signatures" || strings.HasPrefix(option, "--remove-signatures=")
}

// isCompressionOption reports whether option sets the compression format or
// level. podman has no short form of either.
func isCompressionOption(option string) bool {
	for _, name := range []string{"--compression-format", "--compression-level"} {
		if option == name || strings.HasPrefix(option, name+"=") {
			return true
		}
	}

	return false
}
