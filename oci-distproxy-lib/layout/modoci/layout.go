package modoci

import (
	"path"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// Paths of the modified-oci layout on the inner driver.
const (
	blobsDir   = "/blobs"
	refsDir    = "/refs"
	uploadsDir = "/.uploads"

	tagDirName       = "_tag"
	referrersDirName = "_referrers"
)

// ref is a tag or a digest ref of a repository.
type ref struct {
	name string
	tag  string
	dgst digest.Digest
}

func (r ref) String() string {
	if r.tag != "" {
		return r.name + ":" + r.tag
	}

	return r.name + "@" + r.dgst.String()
}

// dir returns the directory that holds the oci-layout and index.json of r.
func (r ref) dir() string {
	if r.tag != "" {
		return path.Join(refsDir, r.name, tagDirName, r.tag)
	}

	return path.Join(refsDir, r.name, "_"+r.dgst.Algorithm().String(), r.dgst.Encoded())
}

func (r ref) layoutFile() string {
	return path.Join(r.dir(), ocispec.ImageLayoutFile)
}

func (r ref) indexFile() string {
	return path.Join(r.dir(), ocispec.ImageIndexFile)
}

func blobPath(dgst digest.Digest) string {
	return path.Join(blobsDir, dgst.Algorithm().String(), dgst.Encoded())
}

func repoDir(name string) string {
	return path.Join(refsDir, name)
}

func referrersDir(name string) string {
	return path.Join(refsDir, name, referrersDirName)
}

func subjectDir(name string, subject digest.Digest) string {
	return path.Join(referrersDir(name), encodeDigest(subject))
}

func referrerFile(name string, subject, referrer digest.Digest) string {
	return path.Join(subjectDir(name, subject), encodeDigest(referrer))
}

func uploadPath(name, id, rest string) string {
	return path.Join(uploadsDir, name, id, rest)
}

// encodeDigest names a digest in a referrers directory. A sha256 digest is
// its hex alone, which is what nearly every referrer uses. Any other
// algorithm is prefixed as <alg>_<hex>. The prefix keeps a digest of another
// algorithm with a 64 hex character encoding from colliding with sha256.
// Neither the names of the registered algorithms nor hex contain an
// underscore, so the first underscore splits the name.
func encodeDigest(dgst digest.Digest) string {
	if dgst.Algorithm() == digest.SHA256 {
		return dgst.Encoded()
	}

	return dgst.Algorithm().String() + "_" + dgst.Encoded()
}

func decodeDigest(name string) (digest.Digest, bool) {
	alg, hex, ok := strings.Cut(name, "_")
	if !ok {
		alg, hex = digest.SHA256.String(), name
	}

	dgst := digest.NewDigestFromEncoded(digest.Algorithm(alg), hex)

	return dgst, dgst.Validate() == nil
}

// revisionAlg returns the algorithm of a digest ref directory name such as
// _sha256. ok is false for _tag, _referrers and unknown names.
func revisionAlg(name string) (digest.Algorithm, bool) {
	s, ok := strings.CutPrefix(name, "_")
	if !ok || name == tagDirName || name == referrersDirName {
		return "", false
	}

	alg := digest.Algorithm(s)

	return alg, alg.Available()
}
