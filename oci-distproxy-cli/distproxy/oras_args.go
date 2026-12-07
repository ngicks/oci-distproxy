package distproxy

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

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

// orasOptions lists the options of one oras command by long name.
type orasOptions struct {
	// values take a value, bools take none.
	values, bools []string
	// shorts maps a shorthand letter to its long name.
	shorts map[byte]string
}

// remoteOrasOptions returns the options that every single-store command
// shares, with values, bools and shorts added.
func remoteOrasOptions(values, bools []string, shorts map[byte]string) orasOptions {
	o := orasOptions{
		values: append([]string{
			"ca-file", "cert-file", "header", "identity-token", "key-file", "oci-layout-path",
			"password", "registry-config", "resolve", "username",
		}, values...),
		bools: append([]string{
			"debug", "identity-token-stdin", "insecure", "oci-layout", "password-stdin",
			"plain-http",
		}, bools...),
		shorts: map[byte]string{'d': "debug", 'H': "header", 'p': "password", 'u': "username"},
	}

	maps.Copy(o.shorts, shorts)

	return o
}

// orasOption is an option found in the arguments of oras.
type orasOption struct {
	// name is the long name of the option.
	name string
	// value is the value written with the option, and "" when none was.
	value    string
	hasValue bool
}

// scanOrasArgs reads args as pflag does for an oras command with options.
// It returns the options by long name and the indexes of the positional
// arguments in args. -- ends the options, and every argument after it is
// positional. An option that options lacks is refused, because the wrapper
// cannot tell whether a value follows it.
func scanOrasArgs(options orasOptions, args []string) ([]orasOption, []int, error) {
	var (
		found      []orasOption
		positional []int
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			for j := i + 1; j < len(args); j++ {
				positional = append(positional, j)
			}

			return found, positional, nil
		case strings.HasPrefix(arg, "--"):
			name, value, hasValue := strings.Cut(arg[2:], "=")

			takesValue, err := options.lookup(arg, name)
			if err != nil {
				return nil, nil, err
			}

			if takesValue && !hasValue {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("option --%s needs a value", name)
				}

				i++
				value, hasValue = args[i], true
			}

			found = append(found, orasOption{name: name, value: value, hasValue: hasValue})
		case strings.HasPrefix(arg, "-") && arg != "-":
			opts, consumed, err := options.scanShorts(arg, args[i+1:])
			if err != nil {
				return nil, nil, err
			}

			i += consumed

			found = append(found, opts...)
		default:
			positional = append(positional, i)
		}
	}

	return found, positional, nil
}

// lookup reports whether the option name takes a value. arg names the option
// in the error.
func (o orasOptions) lookup(arg, name string) (takesValue bool, err error) {
	switch {
	case slices.Contains(o.values, name):
		return true, nil
	case slices.Contains(o.bools, name):
		return false, nil
	}

	return false, fmt.Errorf(
		"unknown option %q: the wrapper passes only the options of oras 1.3.5 it knows", arg,
	)
}

// scanShorts reads a group of shorthand options such as -dk, -ofile or
// -o file. rest are the arguments after arg. It returns how many of rest the
// group consumed.
func (o orasOptions) scanShorts(arg string, rest []string) ([]orasOption, int, error) {
	var found []orasOption

	for j := 1; j < len(arg); j++ {
		name, ok := o.shorts[arg[j]]
		if !ok {
			return nil, 0, fmt.Errorf(
				"unknown option -%c in %q: the wrapper passes only the options of oras 1.3.5 it knows",
				arg[j],
				arg,
			)
		}

		takesValue, _ := o.lookup(arg, name)
		tail := arg[j+1:]

		switch {
		case strings.HasPrefix(tail, "="):
			return append(found, orasOption{name: name, value: tail[1:], hasValue: true}), 0, nil
		case takesValue && tail != "":
			return append(found, orasOption{name: name, value: tail, hasValue: true}), 0, nil
		case takesValue:
			if len(rest) == 0 {
				return nil, 0, fmt.Errorf("option -%c needs a value", arg[j])
			}

			return append(found, orasOption{name: name, value: rest[0], hasValue: true}), 1, nil
		}

		found = append(found, orasOption{name: name})
	}

	return found, 0, nil
}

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
