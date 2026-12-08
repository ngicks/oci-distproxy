// Package distproxy is the service behind the oci-distproxy binary.
//
// The binary has these subcommands:
//
//	oci-distproxy serve [flags]                    serve a store as an OCI registry
//	oci-distproxy prune [flags] [--yes]            remove what an interrupted push left
//	oci-distproxy podman [flags] -- <podman args>  run podman against a store
//	oci-distproxy podman pull [flags] [ref...]     pull images of a store into podman
//	oci-distproxy podman push [flags] <image>      push a podman image into a store
//	oci-distproxy skopeo copy [flags] [ref...] [-- skopeo-copy-options...]
//	                                               copy images from or to a store with skopeo
//	oci-distproxy gpg sign [flags] ref...          sign images of a store with a GnuPG key
//	oci-distproxy gpg verify [flags] ref...        verify the signatures of images of a store
//	oci-distproxy oras cp [flags] [ref...] [-- oras-cp-options...]
//	                                               copy images with their referrers with oras
//	oci-distproxy oras <command> [flags] <ref> [args...] [-- oras-options...]
//	                                               run an oras command against a store
//	oci-distproxy config [--format tmpl]           print the resolved configuration
//	oci-distproxy store hold [flags] [--read-only] hold the lock of a store directory
//	oci-distproxy version                          print the version of the binary
//
// The global flag is --config.
//
// # Configuration
//
// [LoadConfig] merges defaults < config file < environment < explicitly
// set flags. Each layer is a [ConfigPartial], the partial variant the
// partial generator of kamalib derives from [Config], and the layers merge
// through its Merge method. The config file is the --config flag, else
// $OCI_DISTPROXY_CONF, else config.yaml, config.yml or config.json under
// os.UserConfigDir()/oci-distproxy, the first present. An absent file is no
// error. A key of the file that names no field is warned about. A null
// value, such as a key without a value or a section whose keys are all
// commented out, counts as absent and keeps the lower layer. The variables
// of the environment are named by the env and envPrefix tags of Config with
// the prefix OCI_DISTPROXY_. OCI_DISTPROXY_SERVE_ADDR sets the listen
// address.
//
// # Generated code
//
// The workflow of oci-distproxy-cli/kama.yaml generates ConfigPartial with
// its flag methods and writes the field tree of Config into the help text of
// the config subcommand. Regenerate after changing Config:
//
//	go generate ./distproxy
//
// in oci-distproxy-cli. The go:generate directive below runs kama-simple of
// kamalib. The package needs the generated files to build. The spec sets
// allow_type_errors in its defaults, so a renamed or removed field of
// Config, or a deleted generated file, regenerates while the package does
// not type-check.
package distproxy

//go:generate go run github.com/ngicks/kama/kamalib/cmd/kama-simple -C ..
