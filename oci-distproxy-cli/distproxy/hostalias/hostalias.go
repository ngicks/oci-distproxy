// Package hostalias names a registry host as the first path component of a
// repository on a catch-all registry, and reads such a component back.
//
// Container clients accept a port only in the registry host of an image
// ref, and the catch-all name holds the original registry as a path
// component. A path component admits no colon, so a host with a port
// appears under the alias <host>_<port>: registry.corp:5000 becomes
// registry.corp_5000. No host name holds an underscore, so an alias names no
// real registry host and reads back without ambiguity.
//
// Alias lower-cases the host, because host names are case-insensitive and a
// path component admits no upper-case letter. A registry host given as an
// IPv6 address has no alias.
//
// Host reads every component of the form <name>_<port> as a registry host
// with a port. A repository without a registry host whose first component
// only looks like an alias, such as team_1/app, is therefore read as the
// repository app of the registry team:1.
package hostalias

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/distribution/reference"
)

// Alias returns the name of a registry host as a repository path component.
func Alias(host string) (string, error) {
	if strings.ContainsAny(host, "[]") || strings.Count(host, ":") > 1 {
		return "", fmt.Errorf("registry host %q: an IPv6 registry host is not supported", host)
	}

	if !domainRegexp.MatchString(host) {
		return "", fmt.Errorf("invalid registry host %q", host)
	}

	name, port, found := strings.Cut(strings.ToLower(host), ":")
	if !found {
		return name, nil
	}

	// Host reads back only a canonical port, so an alias always names the
	// host it came from.
	if !validPort(port) {
		return "", fmt.Errorf("registry host %q: invalid port %q", host, port)
	}

	return name + "_" + port, nil
}

// Host returns the registry host that a first path component stands for.
func Host(component string) (host string, ok bool) {
	if !pathComponentRegexp.MatchString(component) {
		return "", false
	}

	name, port, found := strings.CutLast(component, "_")
	if !found {
		// podman reads a first component as a registry host when it holds a
		// dot or is localhost. The colon of that rule cannot appear here.
		if strings.Contains(component, ".") || component == "localhost" {
			return component, true
		}

		return "", false
	}

	// A port makes any host name a registry host for podman, as the colon
	// does in localhost:5000 or registry:5000.
	if !validPort(port) || !hostNameRegexp.MatchString(name) {
		return "", false
	}

	return name + ":" + port, true
}

var (
	// domainRegexp is the registry host grammar of image references. The
	// exported regexps of the reference package are not anchored.
	domainRegexp = regexp.MustCompile(`^(?:` + reference.DomainRegexp.String() + `)$`)
	// pathComponentRegexp is the path component grammar of image references.
	pathComponentRegexp = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*$`)
	// hostNameRegexp is a lower-case host name or IPv4 address without port,
	// as the domain grammar of image references admits it.
	hostNameRegexp = regexp.MustCompile(
		`^(?:[a-z0-9]|[a-z0-9][a-z0-9-]*[a-z0-9])(?:\.(?:[a-z0-9]|[a-z0-9][a-z0-9-]*[a-z0-9]))*$`,
	)
)

// validPort reports whether port is a decimal port number from 1 to 65535
// without a leading zero, so each port has exactly one alias.
func validPort(port string) bool {
	if port == "" || port[0] == '0' {
		return false
	}

	n, err := strconv.ParseUint(port, 10, 16)

	return err == nil && n > 0
}
