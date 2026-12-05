package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy/cli"
)

// configLong documents the resolved-config shape so users can write
// --format templates without reading the source.
//
// The workflow of kama.yaml writes the field tree of distproxy.Config
// between the line ending in "this shape:" and the line starting with "Use
// the Go field names". Regenerate instead of editing the tree by hand.
//
//nolint:lll // the generated field tree is as wide as its columns
//kama:textmod config_help
const configLong = `config loads every layer (defaults < file < environment), and prints the
fully-resolved configuration. With no flags it prints indented JSON; with
--format it renders a Go text/template against the config value instead.

The value passed to --format has this shape:
  Config
  ├─ .Store   StoreConfig        # Store locates the store and names its layout.                            (store)
  │   ├─ .Dir       string       #   Dir is the store directory.                                            (store.dir)
  │   ├─ .Tar       string       #   Tar is a tar file that holds an export store.                          (store.tar)
  │   ├─ .Url       string       #   Url is the base url of a flat store on an http file server.            (store.url)
  │   ├─ .UrlWrite  bool         #   UrlWrite writes pushed content to the file server of Url with PUT.     (store.url_write)
  │   ├─ .StageDir  string       #   StageDir holds the uploads in progress of a UrlWrite store.            (store.stage_dir)
  │   ├─ .S3        S3Config     #   S3 locates a store in an S3-compatible bucket.                         (store.s3)
  │   │   ├─ .Bucket     string  #     Bucket is the bucket of the store.                                   (store.s3.bucket)
  │   │   ├─ .Prefix     string  #     Prefix is the key prefix of the store inside the bucket.             (store.s3.prefix)
  │   │   ├─ .Region     string  #     Region is the region of the bucket.                                  (store.s3.region)
  │   │   ├─ .Endpoint   string  #     Endpoint is the url of an S3-compatible service.                     (store.s3.endpoint)
  │   │   └─ .PathStyle  bool    #     PathStyle puts the bucket in the url path instead of the host name.  (store.s3.path_style)
  │   └─ .Layout    string       #   Layout is the store layout: registry, modified-oci or flat.            (store.layout)
  ├─ .Serve   ServeConfig        # Serve configures serve.                                                  (serve)
  │   ├─ .Addr       string      #   Addr is the listen address.                                            (serve.addr)
  │   ├─ .ReadOnly   bool        #   ReadOnly rejects every write.                                          (serve.read_only)
  │   └─ .WriteOnce  bool        #   WriteOnce never rewrites stored content.                               (serve.write_once)
  └─ .Podman  PodmanConfig       # Podman configures the podman wrapper.                                    (podman)
      └─ .Bin  string            #   Bin is the podman executable, a name looked up in PATH or a path.      (podman.bin)
Use the Go field names in --format (e.g. {{.Serve.Addr}}); the default JSON
output uses the keys shown in parentheses.`

const configExample = `  oci-distproxy config
  oci-distproxy config --format '{{.Serve.Addr}}'`

func configCmd(parent *cobra.Command, flagConfig *string) {
	var flagFormat string

	cmd := &cobra.Command{
		Use:               "config",
		Short:             "Print the resolved configuration",
		Long:              configLong,
		Example:           configExample,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConfig(cmd, args, *flagConfig, flagFormat)
		},
	}

	cmd.Flags().StringVarP(
		&flagFormat,
		"format",
		"f",
		"",
		"Go text/template rendered against the resolved config instead of JSON",
	)

	parent.AddCommand(cmd)
}

func runConfig(cmd *cobra.Command, _ []string, flagConfig, flagFormat string) error {
	cfg, warnings, err := distproxy.LoadConfig(distproxy.LoadConfigOption{Path: flagConfig})
	if err != nil {
		return err
	}

	cli.Warnings(cmd.ErrOrStderr(), warnings)

	// cmd.Println would route to stderr.
	return cli.RenderConfig(cmd.OutOrStdout(), cfg, flagFormat)
}
