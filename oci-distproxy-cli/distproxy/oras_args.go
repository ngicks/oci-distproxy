package distproxy

import (
	"fmt"
	"slices"
	"strings"
)

// orasStoreRun is a checked run of a single-store command.
type orasStoreRun struct {
	command orasCommand
	words   []string
	args    []string
	// refIndex is the index of the image ref in args.
	refIndex int
	ref      imageRef
	// tags is the tag list after the first tag of a ref of push or manifest
	// push, with its leading comma, such as ",v2,v3".
	tags string
}

// checkOrasStoreRun finds the image ref in args of the command words, and
// refuses an unknown command, an option the wrapper does not pass and a ref
// that does not parse.
func checkOrasStoreRun(words, args []string) (orasStoreRun, error) {
	command, ok := orasCommands[strings.Join(words, " ")]
	if !ok {
		return orasStoreRun{}, fmt.Errorf("unknown oras command %q", strings.Join(words, " "))
	}

	options, positional, err := scanOrasArgs(command.options, args)
	if err != nil {
		return orasStoreRun{}, err
	}

	for _, o := range options {
		if reason, refused := orasStoreRefusals[o.name]; refused {
			return orasStoreRun{}, fmt.Errorf("option --%s is refused: %s", o.name, reason)
		}
	}

	if len(positional) == 0 {
		return orasStoreRun{}, fmt.Errorf(
			"no image ref: give the image ref by full name, such as %s", fullNameExample,
		)
	}

	run := orasStoreRun{command: command, words: words, args: args, refIndex: positional[0]}

	given := args[run.refIndex]
	if command.tagList {
		if first, rest, found := strings.Cut(given, ","); found {
			given, run.tags = first, ","+rest
		}
	}

	if run.ref, err = parseImageRef(given); err != nil {
		return orasStoreRun{}, err
	}

	return run, nil
}

// orasArgs returns the arguments of oras for a store served at addr: the
// command words, the options of the session, and the arguments of r with the
// image ref rewritten to the session.
func (r orasStoreRun) orasArgs(addr string) []string {
	head := append(slices.Clone(r.words), "--plain-http")
	if r.command.distributionSpec {
		head = append(head, "--distribution-spec", orasReferrersApi)
	}

	args := slices.Clone(r.args)
	args[r.refIndex] = addr + "/" + r.ref.storedString() + r.tags

	return slices.Concat(head, args)
}

// orasCommand is an oras command that the wrapper runs against one store.
type orasCommand struct {
	// write marks a command that writes to the store.
	write bool
	// tagList marks a command whose ref may end in a list of tags, such as
	// name:v1,v2.
	tagList bool
	// distributionSpec marks a command that has --distribution-spec.
	distributionSpec bool
	options          orasOptions
}

// orasCommands are the single-store commands of the wrapper, by their words
// joined with a space. The options are those of oras 1.3.5 without --help.
var orasCommands = map[string]orasCommand{
	"discover": {
		distributionSpec: true,
		options: remoteOrasOptions(
			[]string{
				"artifact-type", "depth", "distribution-spec", "format", "output", "platform",
				"template",
			},
			[]string{"no-tty"},
			map[byte]string{'o': "output"},
		),
	},
	"resolve": {
		options: remoteOrasOptions(
			[]string{"platform"},
			[]string{"full-reference"},
			map[byte]string{'l': "full-reference"},
		),
	},
	"pull": {
		options: remoteOrasOptions(
			[]string{"concurrency", "config", "format", "output", "platform", "template"},
			[]string{"allow-path-traversal", "include-subject", "keep-old-files", "no-tty"},
			map[byte]string{'o': "output", 'T': "allow-path-traversal", 'k': "keep-old-files"},
		),
	},
	"manifest fetch": {
		options: remoteOrasOptions(
			[]string{"format", "media-type", "output", "platform", "template"},
			[]string{"descriptor", "pretty"},
			map[byte]string{'o': "output"},
		),
	},
	"attach": {
		write:            true,
		distributionSpec: true,
		options: remoteOrasOptions(
			[]string{
				"annotation", "annotation-file", "artifact-type", "concurrency", "config",
				"distribution-spec", "export-manifest", "format", "platform", "template",
			},
			[]string{"disable-path-validation", "no-tty"},
			map[byte]string{'a': "annotation"},
		),
	},
	"push": {
		write:   true,
		tagList: true,
		options: remoteOrasOptions(
			[]string{
				"annotation", "annotation-file", "artifact-platform", "artifact-type",
				"concurrency", "config", "export-manifest", "format", "image-spec", "template",
			},
			[]string{"disable-path-validation", "force", "no-tty"},
			map[byte]string{'a': "annotation"},
		),
	},
	"tag": {
		write:   true,
		options: remoteOrasOptions([]string{"concurrency"}, nil, nil),
	},
	"manifest push": {
		write:            true,
		tagList:          true,
		distributionSpec: true,
		options: remoteOrasOptions(
			[]string{"concurrency", "distribution-spec", "media-type"},
			[]string{"descriptor", "pretty"},
			nil,
		),
	},
}

// orasReferrersApi makes oras read and write referrers through the referrers
// API. With the tag scheme oras finds no referrer in a store and loses
// signatures without an error, and a write-once store refuses the update of
// a referrers tag after part of a copy landed.
const orasReferrersApi = "v1.1-referrers-api"

// orasStoreRefusals are the options of a single-store command that the
// wrapper refuses, with the reason.
var orasStoreRefusals = map[string]string{
	"oci-layout":           "the wrapper reaches the store through its session",
	"oci-layout-path":      "the wrapper reaches the store through its session",
	"resolve":              "the wrapper reaches the store through its session",
	"plain-http":           "the wrapper sets it for the session",
	"distribution-spec":    "the wrapper sets it for the session",
	"username":             "the session takes no credentials",
	"password":             "the session takes no credentials",
	"password-stdin":       "the session takes no credentials",
	"identity-token":       "the session takes no credentials",
	"identity-token-stdin": "the session takes no credentials",
	"registry-config":      "the session takes no credentials",
}
