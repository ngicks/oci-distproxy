package distproxy

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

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
