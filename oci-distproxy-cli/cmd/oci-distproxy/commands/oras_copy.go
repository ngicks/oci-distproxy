package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func orasCopyCmd(parent *cobra.Command, flagConfig *string) {
	var flagRefsFile string

	cmd := &cobra.Command{
		Use:   "cp [flags] [ref...] [-- oras-cp-options...]",
		Short: "Copy images with their referrers from or to a store with oras",
		Long: `cp runs oras cp -r for each image ref from the source side to the
destination side. Each side is a store, described by the --src-* or the
--dest-* store flags, or a real remote registry, marked by --src-remote or
--dest-remote. A source store is served read-only and a destination store
writable, each on a random port of 127.0.0.1. The top-level store section of
the config file is ignored; copy.src and copy.dest describe the sides.

Each ref needs its full name with a registry host and a tag or a digest,
such as docker.io/library/ubuntu:24.04. cp refuses a ref without tag and
digest. The ref names the image on both sides. Refs come as arguments and
from --refs-file, one ref per line; - reads standard input, and blank lines
and lines that start with # are skipped.

oras cp -r copies the referrers of each image, of its child manifests and of
its referrers. A remote source yields its referrers too. Signatures of
oci-distproxy gpg sign travel with the image. --platform after -- copies one
platform manifest. The referrers of the index stay behind then.

The options after -- go to every oras cp run unchanged. The wrapper does
not check an option that points oras away from a side, such as
--to-oci-layout or --from-resolve. The wrapper adds -r after these options.
It also adds --from-plain-http or --to-plain-http and the referrers API for
each store side. oras takes the last value of a repeated option.
--recursive=false after -- loses. The options of a remote side pass, such as
--from-username or --from-plain-http.

The exit code is 0 when every ref was copied and 1 when a ref failed. A
failure of the wrapper itself exits with 125.`,
		Example: `  oci-distproxy oras cp --src-remote --dest-dir ./store \
    docker.io/library/busybox:1.37.0
  oci-distproxy oras cp --src-dir ./store --dest-dir ./export \
    --dest-layout flat --refs-file refs.txt
  oci-distproxy oras cp --src-dir ./store --dest-remote \
    registry.corp:5000/team/app:v1 -- --to-username user --to-password pass`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOrasCopy(cmd, args, *flagConfig, flagRefsFile)
		},
	}

	cmd.Flags().StringVar(&flagRefsFile, "refs-file", "",
		"file with one image ref per line, - for standard input")
	registerOrasCopyFlags(cmd)

	parent.AddCommand(cmd)
}

func runOrasCopy(cmd *cobra.Command, args []string, flagConfig, flagRefsFile string) error {
	cfg, err := orasCopyConfig(cmd, flagConfig)
	if err != nil {
		return cli.SkopeoWrapperError(err)
	}

	refs, options := splitAtDash(cmd, args)

	// Without SetIn, SetOut and SetErr the streams are the *os.File values
	// of the process, which oras gets as they are.
	return cli.SkopeoExit(distproxy.OrasCopy(cmd.Context(), cfg, distproxy.OrasCopyRun{
		Refs:     refs,
		RefsFile: flagRefsFile,
		Options:  options,
		Stdin:    cmd.InOrStdin(),
		Stdout:   cmd.OutOrStdout(),
		Stderr:   cmd.ErrOrStderr(),
	}))
}
