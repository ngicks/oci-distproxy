package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

func skopeoCopyCmd(parent *cobra.Command, flagConfig *string) {
	var (
		flagAll      bool
		flagRefsFile string
	)

	cmd := &cobra.Command{
		Use:   "copy [flags] [ref...] [-- skopeo-copy-options...]",
		Short: "Copy images from or to a store with skopeo",
		Long: `copy runs skopeo copy for each image ref from the source side to the
destination side. Each side is a store, described by the --src-* or the
--dest-* store flags, or a real remote registry, marked by --src-remote or
--dest-remote. A source store is served read-only and a destination store
writable, each on a random port of 127.0.0.1. The top-level store section of
the config file is ignored; copy.src and copy.dest describe the sides.

Each ref needs its full name with a registry host, such as
docker.io/library/ubuntu:24.04. A ref without tag and digest copies :latest.
Refs come as arguments and from --refs-file, one ref per line; - reads
standard input, and blank lines and lines that start with # are skipped.
--all copies every tag of a source store in the flat or the modified-oci
layout in place of refs.

Each image is copied with skopeo copy --all --preserve-digests, so every
platform and every digest is kept. When the source is a store, the referrers
of each image are copied by digest as well. A remote source yields images
only. The options after -- pass to every skopeo copy run.

The exit code is 0 when every ref was copied and 1 when a ref failed. A
failure of the wrapper itself exits with 125.`,
		Example: `  oci-distproxy skopeo copy --src-dir ./durable --dest-dir ./export \
    --dest-layout flat docker.io/library/busybox:latest
  oci-distproxy skopeo copy --src-dir ./export --src-layout flat \
    --dest-s3-bucket images --all
  oci-distproxy skopeo copy --src-remote --dest-dir ./durable \
    --refs-file refs.txt -- --src-creds user:pass
  oci-distproxy skopeo copy --src-dir ./durable --dest-remote \
    registry.corp:5000/team/app:v1`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		ValidArgsFunction:     cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSkopeoCopy(cmd, args, *flagConfig, flagAll, flagRefsFile)
		},
	}

	cmd.Flags().BoolVar(&flagAll, "all", false, "copy every tag of the source store")
	cmd.Flags().StringVar(&flagRefsFile, "refs-file", "",
		"file with one image ref per line, - for standard input")
	registerSkopeoCopyFlags(cmd)

	parent.AddCommand(cmd)
}

func runSkopeoCopy(
	cmd *cobra.Command,
	args []string,
	flagConfig string,
	flagAll bool,
	flagRefsFile string,
) error {
	cfg, err := skopeoCopyConfig(cmd, flagConfig)
	if err != nil {
		return cli.SkopeoWrapperError(err)
	}

	refs, options := splitAtDash(cmd, args)

	// Without SetIn, SetOut and SetErr the streams are the *os.File values
	// of the process, which skopeo gets as they are.
	return cli.SkopeoExit(distproxy.SkopeoCopy(cmd.Context(), cfg, distproxy.SkopeoCopyRun{
		Refs:     refs,
		RefsFile: flagRefsFile,
		All:      flagAll,
		Options:  options,
		Stdin:    cmd.InOrStdin(),
		Stdout:   cmd.OutOrStdout(),
		Stderr:   cmd.ErrOrStderr(),
	}))
}
