package s3impl

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// parameters maps p to the parameter map of s3aws.FromParameters, so the
// defaults of the registry apply to every key p leaves out. It also returns
// a description of the service for error messages.
//
// Every value is a string or a bool, because FromParameters formats a nil
// value as the string "<nil>".
func parameters(p Params) (map[string]any, string, error) {
	if p.Bucket == "" {
		return nil, "", errors.New("s3driver: no bucket name")
	}

	root, err := normalizePrefix(p.Prefix)
	if err != nil {
		return nil, "", err
	}

	params := map[string]any{
		"bucket":         p.Bucket,
		"rootdirectory":  root,
		"forcepathstyle": p.PathStyle,
		// Transfer acceleration exists only on AWS. An S3-compatible endpoint
		// rejects the accelerated host names.
		"accelerate": false,
	}

	region := p.Region

	var where string

	if p.Endpoint != "" {
		u, err := parseEndpoint(p.Endpoint)
		if err != nil {
			return nil, "", err
		}

		params["regionendpoint"] = u.Scheme + "://" + u.Host
		params["secure"] = u.Scheme == "https"

		if region == "" {
			region = DefaultEndpointRegion
		}

		where = "endpoint " + u.Scheme + "://" + u.Host
	} else {
		if region == "" {
			return nil, "", errors.New(
				"s3driver: no region: set the region of the bucket," +
					" or an endpoint for an S3-compatible service",
			)
		}

		where = "AWS S3 region " + region
	}

	params["region"] = region

	if p.AccessKey != "" || p.SecretKey != "" {
		params["accesskey"] = p.AccessKey
		params["secretkey"] = p.SecretKey
	}

	return params, where, nil
}

// normalizePrefix returns prefix without empty segments, so the keys come
// out as "a/b/refset.json" for every spelling such as "/a//b/".
//
// The segments "." and ".." are rejected. S3 keeps them as literal key
// parts, while a file system backend or a static website resolves them, and
// the two views of one store would then disagree.
func normalizePrefix(prefix string) (string, error) {
	var segs []string

	for seg := range strings.SplitSeq(prefix, "/") {
		switch seg {
		case "":
		case ".", "..":
			return "", fmt.Errorf("s3driver: prefix %q has the segment %q", prefix, seg)
		default:
			segs = append(segs, seg)
		}
	}

	return strings.Join(segs, "/"), nil
}

// parseEndpoint accepts an absolute http or https url with a host and
// nothing after it.
//
// Errors never echo raw input, because a url with user info carries a
// password: url.Parse treats "user:pass@host:9000" as the scheme "user", and
// *url.Error repeats the whole input.
func parseEndpoint(raw string) (*url.URL, error) {
	// A bare "host:port" parses as the scheme "host" or fails, depending on
	// the host. Requiring "://" gives one clear rule instead.
	if !strings.Contains(raw, "://") {
		return nil, errors.New("s3driver: endpoint needs the scheme http:// or https://")
	}

	u, err := url.Parse(raw)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			return nil, fmt.Errorf("s3driver: invalid endpoint url: %w", ue.Err)
		}

		return nil, errors.New("s3driver: invalid endpoint url")
	}

	if u.User != nil {
		return nil, errors.New("s3driver: endpoint url must not contain user info")
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("s3driver: endpoint %s: the scheme must be http or https", u)
	}

	if u.Host == "" {
		return nil, fmt.Errorf("s3driver: endpoint %s: no host", u)
	}

	// A key path belongs in the prefix. Rejecting a path here keeps one
	// place for it.
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("s3driver: endpoint %s: only scheme, host and port are allowed", u)
	}

	return u, nil
}
