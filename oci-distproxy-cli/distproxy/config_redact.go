package distproxy

import "net/url"

// Redacted returns a copy of c to show to a user. The password, the query
// and the fragment of Url and S3.Endpoint of every store section, Store,
// Copy.Src and Copy.Dest, are masked, because they may hold credentials or
// signatures. A url without a host is replaced as a whole by a placeholder.
// c itself is left as it is.
//
// The s3 driver refuses an endpoint with user info or a query. The config
// command shows the config without opening the store.
func (c Config) Redacted() Config {
	c.Store = c.Store.redacted()
	c.Copy.Src = c.Copy.Src.redacted()
	c.Copy.Dest = c.Copy.Dest.redacted()

	return c
}

func (c StoreConfig) redacted() StoreConfig {
	c.Url = maskUrl(c.Url)
	c.S3.Endpoint = maskUrl(c.S3.Endpoint)

	return c
}

const (
	// masked replaces a secret part of a url, as in url.URL.Redacted.
	masked = "xxxxx"
	// urlPlaceholder replaces a url that openUrlStore rejects as invalid.
	// No part of it is shown, because any part may hold the password.
	urlPlaceholder = "(invalid url, not shown)"
)

// maskUrl keeps the scheme, the user name, the host and the path of raw and
// masks the password, the query and the fragment. It keeps what redactUrl
// keeps and the user name, and shows that the masked parts are set.
func maskUrl(raw string) string {
	if raw == "" {
		return ""
	}

	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Host == "" {
		return urlPlaceholder
	}

	m := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}

	if u.User != nil {
		m.User = url.User(u.User.Username())
		if _, ok := u.User.Password(); ok {
			m.User = url.UserPassword(u.User.Username(), masked)
		}
	}

	if u.RawQuery != "" || u.ForceQuery {
		m.RawQuery = masked
	}

	if u.Fragment != "" {
		m.Fragment = masked
	}

	return m.String()
}
