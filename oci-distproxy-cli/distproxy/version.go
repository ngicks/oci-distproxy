package distproxy

import (
	"runtime/debug"
)

// Version returns the version of the running binary: the module version,
// else the vcs revision with +dirty for a modified tree, else (devel).
// A binary built by go install of a tagged version carries the module
// version. A binary built in a checkout carries the revision.
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return develVersion
	}

	return buildVersion(info)
}

// develVersion is the module version the go command records for a build
// of the main module, and the version of a build without vcs information.
const develVersion = "(devel)"

func buildVersion(info *debug.BuildInfo) string {
	if v := info.Main.Version; v != "" && v != develVersion {
		return v
	}

	var revision, modified string

	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}

	switch {
	case revision == "":
		return develVersion
	case modified == "true":
		return revision + "+dirty"
	default:
		return revision
	}
}
