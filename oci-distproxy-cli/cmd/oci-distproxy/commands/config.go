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
  ├─ .Store   StoreConfig                                  # Store locates the store and names its layout.                              (store)
  │   ├─ .Dir       string                                 #   Dir is the store directory.                                              (store.dir)
  │   ├─ .Tar       string                                 #   Tar is a tar file that holds an export store.                            (store.tar)
  │   ├─ .Url       string                                 #   Url is the base url of a flat store on an http file server.              (store.url)
  │   ├─ .UrlWrite  bool                                   #   UrlWrite writes pushed content to the file server of Url with PUT.       (store.url_write)
  │   ├─ .StageDir  string                                 #   StageDir holds the uploads in progress of a UrlWrite store.              (store.stage_dir)
  │   ├─ .S3        S3Config                               #   S3 locates a store in an S3-compatible bucket.                           (store.s3)
  │   │   ├─ .Bucket     string                            #     Bucket is the bucket of the store.                                     (store.s3.bucket)
  │   │   ├─ .Prefix     string                            #     Prefix is the key prefix of the store inside the bucket.               (store.s3.prefix)
  │   │   ├─ .Region     string                            #     Region is the region of the bucket.                                    (store.s3.region)
  │   │   ├─ .Endpoint   string                            #     Endpoint is the url of an S3-compatible service.                       (store.s3.endpoint)
  │   │   └─ .PathStyle  bool                              #     PathStyle puts the bucket in the url path instead of the host name.    (store.s3.path_style)
  │   ├─ .Ssh       string                                 #   Ssh is a store directory of another node: <host>[:<dir>].                (store.ssh)
  │   └─ .Layout    string                                 #   Layout is the store layout: registry, modified-oci or flat.              (store.layout)
  ├─ .Staged  StagedConfig                                 # Staged locates the staged store.                                           (staged)
  │   └─ .Dir  string                                      #   Dir is the staged store directory.                                       (staged.dir)
  ├─ .Serve   ServeConfig                                  # Serve configures serve.                                                    (serve)
  │   ├─ .Addr       string                                #   Addr is the listen address.                                              (serve.addr)
  │   ├─ .ReadOnly   bool                                  #   ReadOnly rejects every write.                                            (serve.read_only)
  │   └─ .WriteOnce  bool                                  #   WriteOnce never rewrites stored content.                                 (serve.write_once)
  ├─ .Podman  PodmanConfig                                 # Podman configures the podman wrapper.                                      (podman)
  │   ├─ .Bin     string                                   #   Bin is the podman executable, a name looked up in PATH or a path.        (podman.bin)
  │   └─ .Verify  bool                                     #   Verify makes podman pull check the signatures of the pulled images.      (podman.verify)
  ├─ .Copy    CopyConfig                                   # Copy names the two sides of skopeo copy and oras cp.                       (copy)
  │   ├─ .Src         StoreConfig                          #   Src locates the source store.                                            (copy.src)
  │   │   ├─ .Dir       string                             #     Dir is the store directory.                                            (copy.src.dir)
  │   │   ├─ .Tar       string                             #     Tar is a tar file that holds an export store.                          (copy.src.tar)
  │   │   ├─ .Url       string                             #     Url is the base url of a flat store on an http file server.            (copy.src.url)
  │   │   ├─ .UrlWrite  bool                               #     UrlWrite writes pushed content to the file server of Url with PUT.     (copy.src.url_write)
  │   │   ├─ .StageDir  string                             #     StageDir holds the uploads in progress of a UrlWrite store.            (copy.src.stage_dir)
  │   │   ├─ .S3        S3Config                           #     S3 locates a store in an S3-compatible bucket.                         (copy.src.s3)
  │   │   │   ├─ .Bucket     string                        #       Bucket is the bucket of the store.                                   (copy.src.s3.bucket)
  │   │   │   ├─ .Prefix     string                        #       Prefix is the key prefix of the store inside the bucket.             (copy.src.s3.prefix)
  │   │   │   ├─ .Region     string                        #       Region is the region of the bucket.                                  (copy.src.s3.region)
  │   │   │   ├─ .Endpoint   string                        #       Endpoint is the url of an S3-compatible service.                     (copy.src.s3.endpoint)
  │   │   │   └─ .PathStyle  bool                          #       PathStyle puts the bucket in the url path instead of the host name.  (copy.src.s3.path_style)
  │   │   ├─ .Ssh       string                             #     Ssh is a store directory of another node: <host>[:<dir>].              (copy.src.ssh)
  │   │   └─ .Layout    string                             #     Layout is the store layout: registry, modified-oci or flat.            (copy.src.layout)
  │   ├─ .Dest        StoreConfig                          #   Dest locates the destination store.                                      (copy.dest)
  │   │   ├─ .Dir       string                             #     Dir is the store directory.                                            (copy.dest.dir)
  │   │   ├─ .Tar       string                             #     Tar is a tar file that holds an export store.                          (copy.dest.tar)
  │   │   ├─ .Url       string                             #     Url is the base url of a flat store on an http file server.            (copy.dest.url)
  │   │   ├─ .UrlWrite  bool                               #     UrlWrite writes pushed content to the file server of Url with PUT.     (copy.dest.url_write)
  │   │   ├─ .StageDir  string                             #     StageDir holds the uploads in progress of a UrlWrite store.            (copy.dest.stage_dir)
  │   │   ├─ .S3        S3Config                           #     S3 locates a store in an S3-compatible bucket.                         (copy.dest.s3)
  │   │   │   ├─ .Bucket     string                        #       Bucket is the bucket of the store.                                   (copy.dest.s3.bucket)
  │   │   │   ├─ .Prefix     string                        #       Prefix is the key prefix of the store inside the bucket.             (copy.dest.s3.prefix)
  │   │   │   ├─ .Region     string                        #       Region is the region of the bucket.                                  (copy.dest.s3.region)
  │   │   │   ├─ .Endpoint   string                        #       Endpoint is the url of an S3-compatible service.                     (copy.dest.s3.endpoint)
  │   │   │   └─ .PathStyle  bool                          #       PathStyle puts the bucket in the url path instead of the host name.  (copy.dest.s3.path_style)
  │   │   ├─ .Ssh       string                             #     Ssh is a store directory of another node: <host>[:<dir>].              (copy.dest.ssh)
  │   │   └─ .Layout    string                             #     Layout is the store layout: registry, modified-oci or flat.            (copy.dest.layout)
  │   ├─ .SrcRemote   bool                                 #   SrcRemote marks the source as a real remote registry.                    (copy.src_remote)
  │   └─ .DestRemote  bool                                 #   DestRemote marks the destination as a real remote registry.              (copy.dest_remote)
  ├─ .Skopeo  SkopeoConfig                                 # Skopeo configures the skopeo wrapper.                                      (skopeo)
  │   └─ .Bin  string                                      #   Bin is the skopeo executable, a name looked up in PATH or a path.        (skopeo.bin)
  ├─ .Gpg     GpgConfig                                    # Gpg configures gpg sign and gpg verify.                                    (gpg)
  │   ├─ .Sign    GpgSignConfig                            #   Sign configures gpg sign.                                                (gpg.sign)
  │   │   ├─ .Key             string                       #     Key is the full fingerprint of the signing key in the GnuPG keyring.   (gpg.sign.key)
  │   │   └─ .PassphraseFile  string                       #     PassphraseFile is the path of the passphrase file of the signing key.  (gpg.sign.passphrase_file)
  │   └─ .Verify  GpgVerifyConfig                          #   Verify configures gpg verify.                                            (gpg.verify)
  │       ├─ .KeyFile       string                         #     KeyFile is the path of the file that holds the trusted public keys.    (gpg.verify.key_file)
  │       └─ .Fingerprints  []string                       #     Fingerprints are the full fingerprints of the trusted keys.            (gpg.verify.fingerprints)
  │           └─ index .Gpg.Verify.Fingerprints i  string  #       element i; range .Gpg.Verify.Fingerprints                            (gpg.verify.fingerprints[i])
  ├─ .Oras    OrasConfig                                   # Oras configures the oras wrapper.                                          (oras)
  │   └─ .Bin  string                                      #   Bin is the oras executable, a name looked up in PATH or a path.          (oras.bin)
  ├─ .Ssh     SshConfig                                    # Ssh configures the ssh command of an --ssh store.                          (ssh)
  │   └─ .Bin  string                                      #   Bin is the ssh executable, a name looked up in PATH or a path.           (ssh.bin)
  └─ .Scp     ScpConfig                                    # Scp configures the far node of an --ssh store.                             (scp)
      └─ .RemoteBin  string                                #   RemoteBin is the oci-distproxy executable on the far node.               (scp.remote_bin)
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
