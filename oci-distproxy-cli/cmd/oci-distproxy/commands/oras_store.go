package commands

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// orasStoreCommand describes one single-store command of oras.
type orasStoreCommand struct {
	// words name the oras command, such as manifest fetch.
	words   []string
	use     string
	short   string
	long    string
	example string
}

func orasStoreCmd(parent *cobra.Command, flagConfig *string, c orasStoreCommand) {
	cmd := &cobra.Command{
		Use:                   c.use,
		Short:                 c.short,
		Long:                  c.long + orasStoreLong,
		Example:               c.example,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOrasStore(cmd, args, *flagConfig, c.words)
		},
	}

	registerOrasStoreFlags(cmd)

	parent.AddCommand(cmd)
}

func orasManifestCmd(parent *cobra.Command, flagConfig *string) {
	cmd := &cobra.Command{
		Use:   "manifest",
		Short: "Fetch and push manifests of a store with oras",
	}

	for _, c := range orasManifestCommands {
		orasStoreCmd(cmd, flagConfig, c)
	}

	parent.AddCommand(cmd)
}

func runOrasStore(cmd *cobra.Command, args []string, flagConfig string, words []string) error {
	cfg, err := orasStoreConfig(cmd, flagConfig)
	if err != nil {
		return cli.SkopeoWrapperError(err)
	}

	// The words before and after -- join, because oras takes its options and
	// arguments in any order. A second -- reaches oras as it is and ends the
	// options of oras there.
	before, after := splitAtDash(cmd, args)

	// Without SetIn, SetOut and SetErr the streams are the *os.File values
	// of the process, which oras gets as they are.
	return cli.SkopeoExit(distproxy.OrasRunCommand(cmd.Context(), cfg, distproxy.OrasRun{
		Command: words,
		Args:    slices.Concat(before, after),
		Stdin:   cmd.InOrStdin(),
		Stdout:  cmd.OutOrStdout(),
		Stderr:  cmd.ErrOrStderr(),
	}))
}

// orasStoreLong is the part of the help text that every single-store
// command shares.
const orasStoreLong = `

The image ref needs its full name with a registry host, such as
docker.io/library/ubuntu:24.04. The wrapper serves the store on a random
port of 127.0.0.1. oras receives the ref with the address of the server in
place of the registry host. oras runs in the current directory. File
arguments pass unchanged.

Options of oras go after --. The wrapper adds --plain-http and refuses
--plain-http, --distribution-spec, --oci-layout, --oci-layout-path,
--resolve, the credential options and every option that oras 1.3.5 does
not have for the command.

The exit code is the exit code of oras. A failure of the wrapper itself
exits with 125.`

// orasStoreCommands lists the single-store commands under oras and under
// oras manifest.
var (
	orasStoreCommands = []orasStoreCommand{
		{
			words: []string{"discover"},
			use:   "discover [flags] <ref> [-- oras-options...]",
			short: "List the referrers of an image of a store",
			long: `discover runs oras discover on an image of the store. The store is served
read-only. oras reads the referrers through the referrers API.`,
			example: `  oci-distproxy oras discover --dir ./store docker.io/library/busybox:1.37.0
  oci-distproxy oras discover --dir ./store docker.io/library/busybox:1.37.0 \
    -- --format json`,
		},
		{
			words: []string{"resolve"},
			use:   "resolve [flags] <ref> [-- oras-options...]",
			short: "Print the digest of an image of a store",
			long: `resolve runs oras resolve on an image of the store. The store is served
read-only.`,
			example: `  oci-distproxy oras resolve --dir ./store docker.io/library/busybox:1.37.0`,
		},
		{
			words: []string{"pull"},
			use:   "pull [flags] <ref> [-- oras-options...]",
			short: "Pull the files of an artifact of a store",
			long: `pull runs oras pull on an artifact of the store. The store is served
read-only. oras writes the files into the current directory. --output after
-- names another directory.`,
			example: `  oci-distproxy oras pull --dir ./store registry.corp:5000/team/notes:v1 \
    -- --output ./notes`,
		},
		{
			words: []string{"attach"},
			use:   "attach [flags] <ref> <file>... [-- oras-options...]",
			short: "Attach files to an image of a store as a referrer",
			long: `attach runs oras attach on an image of the store. The store must take
writes. oras writes the referrer through the referrers API. A file whose
name starts with - goes after a second --. -- -- -sbom.json attaches the
file -sbom.json.`,
			example: `  oci-distproxy oras attach --dir ./store docker.io/library/busybox:1.37.0 \
    sbom.json -- --artifact-type application/spdx+json`,
		},
		{
			words: []string{"push"},
			use:   "push [flags] <ref>[,<tag>...] <file>... [-- oras-options...]",
			short: "Push files into a store as an artifact",
			long: `push runs oras push into the store. The store must take writes. A ref
may list more tags after its first tag. A comma separates the tags. A file
whose name starts with - goes after a second --. -- -- -notes.txt pushes the
file -notes.txt.`,
			example: `  oci-distproxy oras push --dir ./store registry.corp:5000/team/notes:v1,v2 \
    notes.txt`,
		},
		{
			words: []string{"tag"},
			use:   "tag [flags] <ref> <tag>... [-- oras-options...]",
			short: "Tag an image of a store",
			long: `tag runs oras tag on an image of the store. The store must take writes.
The new tags name the repository of the ref.`,
			example: `  oci-distproxy oras tag --dir ./store docker.io/library/busybox:1.37.0 \
    1.37 1`,
		},
	}

	orasManifestCommands = []orasStoreCommand{
		{
			words: []string{"manifest", "fetch"},
			use:   "fetch [flags] <ref> [-- oras-options...]",
			short: "Print a manifest of a store",
			long: `fetch runs oras manifest fetch on a manifest of the store. The store is
served read-only.`,
			example: `  oci-distproxy oras manifest fetch --dir ./store \
    docker.io/library/busybox:1.37.0 -- --pretty`,
		},
		{
			words: []string{"manifest", "push"},
			use:   "push [flags] <ref>[,<tag>...] <file> [-- oras-options...]",
			short: "Push a manifest file into a store",
			long: `push runs oras manifest push into the store. The store must take writes.
The store must already hold the blobs and manifests that the manifest names.
A file whose name starts with - goes after a second --. -- -- -manifest.json
pushes the file -manifest.json.`,
			example: `  oci-distproxy oras manifest push --dir ./store \
    registry.corp:5000/team/app:v1 manifest.json`,
		},
	}
)
