package commands

import (
	"strings"
	"time"

	"github.com/ngicks/option/und"
	"github.com/spf13/cobra"

	"github.com/ngicks/oci-distproxy/oci-distproxy-cli/distproxy"
)

// registerCopyFlags defines the flags of both sides of a copy command: the
// store and s3 flags once with the prefix src- and once with dest-, and
// --src-remote and --dest-remote. copyFlags reads them back.
func registerCopyFlags(cmd *cobra.Command) {
	for _, f := range copySideFlagSets(cmd.Flags()) {
		registerStoreFlags(f)
	}

	(&distproxy.CopyConfigPartial{}).RegisterFlags(cmd.Flags())
}

// copyFlags reads the flags of registerCopyFlags back. A side holds only
// the store flags set on cmd.
func copyFlags(cmd *cobra.Command) (distproxy.CopyConfigPartial, error) {
	var p distproxy.CopyConfigPartial
	if err := p.FromFlagSet(cmd.Flags()); err != nil {
		return distproxy.CopyConfigPartial{}, err
	}

	sides := copySideFlagSets(cmd.Flags())

	src, err := readStoreFlags(sides[0])
	if err != nil {
		return distproxy.CopyConfigPartial{}, err
	}

	dest, err := readStoreFlags(sides[1])
	if err != nil {
		return distproxy.CopyConfigPartial{}, err
	}

	p.Src, p.Dest = und.Defined(src), und.Defined(dest)

	return p, nil
}

// copySideFlagSets returns the source side and the destination side of f.
func copySideFlagSets(f distproxy.PartialFlagSet) [2]prefixFlagSet {
	return [2]prefixFlagSet{
		{flags: f, prefix: "src-", usage: "source: "},
		{flags: f, prefix: "dest-", usage: "destination: "},
	}
}

// prefixFlagSet puts prefix in front of every flag name that passes through
// it, so that the generated RegisterFlags and FromFlagSet define and read the
// flags of one config section twice on one flag set, such as --src-dir and
// --dest-dir for the two store sections of copy.
//
// The partial generator of kamalib has no option for a flag name prefix.
// prefixFlagSet stands in for that option; remove it once the generator has
// one.
//
// A prefixed flag gets no shorthand: the shorthand of the unprefixed flag
// would be taken twice.
type prefixFlagSet struct {
	flags distproxy.PartialFlagSet
	// prefix goes before every flag name, e.g. "src-".
	prefix string
	// usage goes before every usage text, e.g. "source: ".
	usage string
}

var _ distproxy.PartialFlagSet = prefixFlagSet{}

func (f prefixFlagSet) name(name string) string {
	return f.prefix + name
}

// usageOf also prefixes the flag names that the usage text mentions, such as
// --url-write in the usage of --stage-dir.
func (f prefixFlagSet) usageOf(usage string) string {
	return f.usage + strings.ReplaceAll(usage, "--", "--"+f.prefix)
}

func (f prefixFlagSet) BoolP(name, _ string, value bool, usage string) *bool {
	return f.flags.BoolP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) Changed(name string) bool {
	return f.flags.Changed(f.name(name))
}

func (f prefixFlagSet) DurationP(
	name, _ string,
	value time.Duration,
	usage string,
) *time.Duration {
	return f.flags.DurationP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) Float64P(name, _ string, value float64, usage string) *float64 {
	return f.flags.Float64P(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) GetBool(name string) (bool, error) {
	return f.flags.GetBool(f.name(name))
}

func (f prefixFlagSet) GetDuration(name string) (time.Duration, error) {
	return f.flags.GetDuration(f.name(name))
}

func (f prefixFlagSet) GetFloat64(name string) (float64, error) {
	return f.flags.GetFloat64(f.name(name))
}

func (f prefixFlagSet) GetInt(name string) (int, error) {
	return f.flags.GetInt(f.name(name))
}

func (f prefixFlagSet) GetInt64(name string) (int64, error) {
	return f.flags.GetInt64(f.name(name))
}

func (f prefixFlagSet) GetString(name string) (string, error) {
	return f.flags.GetString(f.name(name))
}

func (f prefixFlagSet) GetStringSlice(name string) ([]string, error) {
	return f.flags.GetStringSlice(f.name(name))
}

func (f prefixFlagSet) GetStringToString(name string) (map[string]string, error) {
	return f.flags.GetStringToString(f.name(name))
}

func (f prefixFlagSet) GetUint(name string) (uint, error) {
	return f.flags.GetUint(f.name(name))
}

func (f prefixFlagSet) GetUint64(name string) (uint64, error) {
	return f.flags.GetUint64(f.name(name))
}

func (f prefixFlagSet) Int64P(name, _ string, value int64, usage string) *int64 {
	return f.flags.Int64P(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) IntP(name, _ string, value int, usage string) *int {
	return f.flags.IntP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) StringP(name, _, value, usage string) *string {
	return f.flags.StringP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) StringSliceP(name, _ string, value []string, usage string) *[]string {
	return f.flags.StringSliceP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) StringToStringP(
	name, _ string,
	value map[string]string,
	usage string,
) *map[string]string {
	return f.flags.StringToStringP(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) Uint64P(name, _ string, value uint64, usage string) *uint64 {
	return f.flags.Uint64P(f.name(name), "", value, f.usageOf(usage))
}

func (f prefixFlagSet) UintP(name, _ string, value uint, usage string) *uint {
	return f.flags.UintP(f.name(name), "", value, f.usageOf(usage))
}
