package distproxy

import (
	"fmt"
	"slices"
	"strings"
)

// orasStoreRun is a checked run of a single-store command.
type orasStoreRun struct {
	command  orasCommand
	words    []string
	ref      imageRef
	operands []string
	options  []string
	// tags is the tag list after the first tag of a ref of push or manifest
	// push, with its leading comma, such as ",v2,v3".
	tags string
}

// checkOrasStoreRun takes the first of args as the image ref and the rest as
// operands, and refuses an unknown command, a missing ref and a ref that
// does not parse. options pass unread.
func checkOrasStoreRun(words, args, options []string) (orasStoreRun, error) {
	command, ok := orasCommands[strings.Join(words, " ")]
	if !ok {
		return orasStoreRun{}, fmt.Errorf("unknown oras command %q", strings.Join(words, " "))
	}

	if len(args) == 0 {
		return orasStoreRun{}, fmt.Errorf(
			"no image ref: give the image ref by full name before --, such as %s",
			fullNameExample,
		)
	}

	run := orasStoreRun{command: command, words: words, operands: args[1:], options: options}

	given := args[0]
	if command.tagList {
		if first, rest, found := strings.Cut(given, ","); found {
			given, run.tags = first, ","+rest
		}
	}

	var err error
	if run.ref, err = parseImageRef(given); err != nil {
		return orasStoreRun{}, err
	}

	return run, nil
}

// orasArgs returns the arguments of oras for a store served at addr: the
// command words, the options of the caller, the options of the session, and
// after -- the ref rewritten to the session with the operands.
func (r orasStoreRun) orasArgs(addr string) []string {
	session := []string{"--plain-http"}
	if r.command.distributionSpec {
		session = append(session, "--distribution-spec", orasReferrersApi)
	}

	return slices.Concat(
		r.words,
		r.options,
		session,
		[]string{"--", addr + "/" + r.ref.storedString() + r.tags},
		r.operands,
	)
}

// orasCommand is an oras command that the wrapper runs against one store.
type orasCommand struct {
	// write marks a command that writes to the store.
	write bool
	// tagList marks a command whose ref may end in a list of tags, such as
	// name:v1,v2.
	tagList bool
	// distributionSpec marks a command that has --distribution-spec. oras
	// refuses the option on the other commands.
	distributionSpec bool
}

// orasCommands are the single-store commands of the wrapper, by their words
// joined with a space.
var orasCommands = map[string]orasCommand{
	"discover":       {distributionSpec: true},
	"resolve":        {},
	"pull":           {},
	"manifest fetch": {},
	"attach":         {write: true, distributionSpec: true},
	"push":           {write: true, tagList: true},
	"tag":            {write: true},
	"manifest push":  {write: true, tagList: true, distributionSpec: true},
}

// orasReferrersApi makes oras read and write referrers through the referrers
// API. With the tag scheme oras finds no referrer in a store and loses
// signatures without an error, and a write-once store refuses the update of
// a referrers tag after part of a copy landed.
const orasReferrersApi = "v1.1-referrers-api"
