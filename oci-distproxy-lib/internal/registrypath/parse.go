package registrypath

import (
	"strings"

	"github.com/opencontainers/go-digest"
)

// parseBlob parses the segments below BlobsRoot.
func parseBlob(segs []string) Path {
	switch len(segs) {
	case 0:
		return Path{Kind: KindBlobs}
	case 1:
		if alg, ok := algorithm(segs[0]); ok {
			return Path{Kind: KindBlobAlg, Alg: alg}
		}
	case 2:
		if alg, ok := algorithm(segs[0]); ok && len(segs[1]) == 2 {
			return Path{Kind: KindBlobFanout, Alg: alg, Fanout: segs[1]}
		}
	case 3, 4:
		dgst, ok := parseDigest(segs[0], segs[2])
		if !ok || segs[1] != segs[2][:2] {
			return Path{}
		}

		if len(segs) == 3 {
			return Path{Kind: KindBlobDir, Digest: dgst}
		}

		if segs[3] == "data" {
			return Path{Kind: KindBlobData, Digest: dgst}
		}
	}

	return Path{}
}

// parseRepository parses the segments below RepositoriesRoot.
func parseRepository(segs []string) Path {
	if len(segs) == 0 {
		return Path{Kind: KindRepositories}
	}

	i := 0
	for i < len(segs) && !strings.HasPrefix(segs[i], "_") {
		i++
	}

	if i == 0 {
		return Path{}
	}

	name := strings.Join(segs[:i], "/")
	if i == len(segs) {
		return Path{Kind: KindRepository, Name: name}
	}

	var p Path

	rest := segs[i+1:]

	switch segs[i] {
	case "_manifests":
		p = parseManifests(rest)
	case "_layers":
		p = parseLinkTree(rest, KindLayers, KindLayerAlg, KindLayerDir, KindLayerLink)
	case "_uploads":
		p = parseUploads(rest)
	case "_referrers":
		p = parseReferrers(rest)
	default:
		p = Path{Kind: KindRepositoryOther, Rest: strings.Join(segs[i:], "/")}
	}

	if p.Kind != KindUnknown {
		p.Name = name
	}

	return p
}

func parseManifests(segs []string) Path {
	if len(segs) == 0 {
		return Path{Kind: KindManifests}
	}

	switch segs[0] {
	case "revisions":
		return parseLinkTree(
			segs[1:], KindRevisions, KindRevisionAlg, KindRevisionDir, KindRevisionLink,
		)
	case "tags":
		return parseTags(segs[1:])
	default:
		return Path{}
	}
}

func parseTags(segs []string) Path {
	if len(segs) == 0 {
		return Path{Kind: KindTags}
	}

	tag := segs[0]
	rest := segs[1:]

	switch {
	case len(rest) == 0:
		return Path{Kind: KindTagDir, Tag: tag}
	case rest[0] == "current" && len(rest) == 1:
		return Path{Kind: KindTagCurrentDir, Tag: tag}
	case rest[0] == "current" && len(rest) == 2 && rest[1] == "link":
		return Path{Kind: KindTagCurrentLink, Tag: tag}
	case rest[0] == "index":
		return Path{Kind: KindTagIndex, Tag: tag, Rest: strings.Join(rest, "/")}
	default:
		return Path{}
	}
}

// parseLinkTree parses <alg>/<hex>/link below a directory of link files.
func parseLinkTree(segs []string, root, algDir, dir, link Kind) Path {
	switch len(segs) {
	case 0:
		return Path{Kind: root}
	case 1:
		if alg, ok := algorithm(segs[0]); ok {
			return Path{Kind: algDir, Alg: alg}
		}
	case 2, 3:
		dgst, ok := parseDigest(segs[0], segs[1])
		if !ok {
			return Path{}
		}

		if len(segs) == 2 {
			return Path{Kind: dir, Digest: dgst}
		}

		if segs[2] == "link" {
			return Path{Kind: link, Digest: dgst}
		}
	}

	return Path{}
}

func parseUploads(segs []string) Path {
	if len(segs) == 0 {
		return Path{Kind: KindUploads}
	}

	return Path{Kind: KindUpload, UploadId: segs[0], Rest: strings.Join(segs[1:], "/")}
}

// parseReferrers parses <alg>/<subject hex>/<alg>/<hex>/link, the referrers
// index of registrylayout.Store.
func parseReferrers(segs []string) Path {
	if len(segs) < 2 {
		return parseLinkTree(segs, KindReferrers, KindReferrerSubjectAlg, KindUnknown, KindUnknown)
	}

	subject, ok := parseDigest(segs[0], segs[1])
	if !ok {
		return Path{}
	}

	p := parseLinkTree(
		segs[2:], KindReferrerSubject, KindReferrerAlg, KindReferrerDir, KindReferrerLink,
	)
	if p.Kind != KindUnknown {
		p.Subject = subject
	}

	return p
}

func algorithm(seg string) (digest.Algorithm, bool) {
	alg := digest.Algorithm(seg)
	return alg, alg.Available()
}

func parseDigest(alg, hex string) (digest.Digest, bool) {
	dgst := digest.NewDigestFromEncoded(digest.Algorithm(alg), hex)
	return dgst, dgst.Validate() == nil
}
