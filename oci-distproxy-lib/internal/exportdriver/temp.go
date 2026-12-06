package exportdriver

import "regexp"

// TempTarget returns the name of the file a temporary file of
// vrootdriver.PutContent or of the alias copy was written for. Both name it
// <target>.<crypto/rand.Text()>.tmp, and Text gives 26 characters of the
// base32 alphabet of RFC 4648.
func TempTarget(name string) (string, bool) {
	m := tempRegexp.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}

	return m[1], true
}

var tempRegexp = regexp.MustCompile(`^(.+)\.[A-Z2-7]{26}\.tmp$`)
