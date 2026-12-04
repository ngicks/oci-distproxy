package registrypath

import (
	"path"
	"strings"

	"github.com/opencontainers/go-digest"
)

const (
	// Root is where the registry keeps everything when its storage has no
	// root directory configured, which is how the server runs it.
	Root             = "/docker/registry/v2"
	BlobsRoot        = Root + "/blobs"
	RepositoriesRoot = Root + "/repositories"
)

// Kind names what a registry storage path addresses.
type Kind int

const (
	KindUnknown Kind = iota
	// KindPrefix is "/" or a directory above BlobsRoot and RepositoriesRoot.
	// Path.Rest holds the path.
	KindPrefix
	KindBlobs      // blobs
	KindBlobAlg    // blobs/<alg>
	KindBlobFanout // blobs/<alg>/<first two hex>
	KindBlobDir    // blobs/<alg>/<first two hex>/<hex>
	KindBlobData   // blobs/<alg>/<first two hex>/<hex>/data
	KindRepositories
	// KindRepository is repositories/<name>. The registry does not tell a
	// repository from a namespace directory above other repositories, so
	// Path.Name may name either.
	KindRepository
	KindManifests      // <name>/_manifests
	KindRevisions      // <name>/_manifests/revisions
	KindRevisionAlg    // <name>/_manifests/revisions/<alg>
	KindRevisionDir    // <name>/_manifests/revisions/<alg>/<hex>
	KindRevisionLink   // <name>/_manifests/revisions/<alg>/<hex>/link
	KindTags           // <name>/_manifests/tags
	KindTagDir         // <name>/_manifests/tags/<tag>
	KindTagCurrentDir  // <name>/_manifests/tags/<tag>/current
	KindTagCurrentLink // <name>/_manifests/tags/<tag>/current/link
	// KindTagIndex is <name>/_manifests/tags/<tag>/index or a path below it.
	// Path.Rest holds the part from "index" on.
	KindTagIndex
	KindLayers    // <name>/_layers
	KindLayerAlg  // <name>/_layers/<alg>
	KindLayerDir  // <name>/_layers/<alg>/<hex>
	KindLayerLink // <name>/_layers/<alg>/<hex>/link
	KindUploads   // <name>/_uploads
	// KindUpload is <name>/_uploads/<id> or a path below it. Path.Rest holds
	// the part below the id.
	KindUpload
	KindReferrers          // <name>/_referrers
	KindReferrerSubjectAlg // <name>/_referrers/<alg>
	KindReferrerSubject    // <name>/_referrers/<alg>/<subject hex>
	KindReferrerAlg        // <name>/_referrers/<alg>/<subject hex>/<alg>
	KindReferrerDir        // <name>/_referrers/<alg>/<subject hex>/<alg>/<hex>
	KindReferrerLink       // <name>/_referrers/<alg>/<subject hex>/<alg>/<hex>/link
	// KindRepositoryOther is a directory of a repository whose name starts
	// with an underscore and which the registry does not use, or a path
	// below one. Path.Rest holds the part from that directory on.
	KindRepositoryOther
)

// Path is a parsed registry storage path. Each kind sets the fields its path
// contains and leaves the others zero.
type Path struct {
	Kind Kind
	// Name is the repository name.
	Name string
	// Digest is the blob, revision, layer or referrer digest.
	Digest digest.Digest
	// Subject is the subject digest of a referrers path.
	Subject digest.Digest
	// Alg is the algorithm of an algorithm directory. Under _referrers it is
	// the algorithm of the referrer, once the subject is known.
	Alg digest.Algorithm
	// Fanout is the two-character directory of KindBlobFanout.
	Fanout   string
	Tag      string
	UploadId string
	Rest     string
}

// Parse parses an absolute registry storage path. A path that the registry
// never builds parses as KindUnknown.
//
// Repository name components cannot start with an underscore, so the first
// such segment below RepositoriesRoot ends the name. Later segments may be
// tags, which can start with an underscore.
func Parse(p string) Path {
	if p == "/" || p == "/docker" || p == "/docker/registry" || p == Root {
		return Path{Kind: KindPrefix, Rest: p}
	}

	if !clean(p) {
		return Path{}
	}

	if rest, ok := cutDir(p, BlobsRoot); ok {
		return parseBlob(rest)
	}

	if rest, ok := cutDir(p, RepositoriesRoot); ok {
		return parseRepository(rest)
	}

	return Path{}
}

// String builds the registry path of p. It is the inverse of Parse for every
// kind but KindUnknown, which gives "".
func (p Path) String() string {
	repo := path.Join(RepositoriesRoot, p.Name)

	switch p.Kind {
	case KindPrefix:
		return p.Rest
	case KindBlobs:
		return BlobsRoot
	case KindBlobAlg:
		return path.Join(BlobsRoot, p.Alg.String())
	case KindBlobFanout:
		return path.Join(BlobsRoot, p.Alg.String(), p.Fanout)
	case KindBlobDir:
		return blobDir(p.Digest)
	case KindBlobData:
		return path.Join(blobDir(p.Digest), "data")
	case KindRepositories:
		return RepositoriesRoot
	case KindRepository:
		return repo
	case KindManifests:
		return path.Join(repo, "_manifests")
	case KindRevisions:
		return path.Join(repo, "_manifests/revisions")
	case KindRevisionAlg:
		return path.Join(repo, "_manifests/revisions", p.Alg.String())
	case KindRevisionDir:
		return path.Join(repo, "_manifests/revisions", digestDir(p.Digest))
	case KindRevisionLink:
		return path.Join(repo, "_manifests/revisions", digestDir(p.Digest), "link")
	case KindTags:
		return path.Join(repo, "_manifests/tags")
	case KindTagDir:
		return path.Join(repo, "_manifests/tags", p.Tag)
	case KindTagCurrentDir:
		return path.Join(repo, "_manifests/tags", p.Tag, "current")
	case KindTagCurrentLink:
		return path.Join(repo, "_manifests/tags", p.Tag, "current/link")
	case KindTagIndex:
		return path.Join(repo, "_manifests/tags", p.Tag, p.Rest)
	case KindLayers:
		return path.Join(repo, "_layers")
	case KindLayerAlg:
		return path.Join(repo, "_layers", p.Alg.String())
	case KindLayerDir:
		return path.Join(repo, "_layers", digestDir(p.Digest))
	case KindLayerLink:
		return path.Join(repo, "_layers", digestDir(p.Digest), "link")
	case KindUploads:
		return path.Join(repo, "_uploads")
	case KindUpload:
		return path.Join(repo, "_uploads", p.UploadId, p.Rest)
	case KindReferrers:
		return path.Join(repo, "_referrers")
	case KindReferrerSubjectAlg:
		return path.Join(repo, "_referrers", p.Alg.String())
	case KindReferrerSubject:
		return path.Join(repo, "_referrers", digestDir(p.Subject))
	case KindReferrerAlg:
		return path.Join(repo, "_referrers", digestDir(p.Subject), p.Alg.String())
	case KindReferrerDir:
		return path.Join(repo, "_referrers", digestDir(p.Subject), digestDir(p.Digest))
	case KindReferrerLink:
		return path.Join(
			repo, "_referrers", digestDir(p.Subject), digestDir(p.Digest), "link",
		)
	case KindRepositoryOther:
		return path.Join(repo, p.Rest)
	default:
		return ""
	}
}

// IsUpload reports whether p lies in the upload directory of a repository.
func IsUpload(p string) bool {
	k := Parse(p).Kind
	return k == KindUploads || k == KindUpload
}

// IsBlobData reports whether p is the data file of a blob.
func IsBlobData(p string) bool {
	return Parse(p).Kind == KindBlobData
}

// clean rejects empty, "." and ".." segments, which the registry never
// builds and which could step out of a directory once mapped elsewhere.
func clean(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}

	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}

	return true
}

// cutDir returns the segments of p below dir. ok is false when p is neither
// dir nor below it.
func cutDir(p, dir string) ([]string, bool) {
	if p == dir {
		return nil, true
	}

	rest, ok := strings.CutPrefix(p, dir+"/")
	if !ok {
		return nil, false
	}

	return strings.Split(rest, "/"), true
}

func blobDir(dgst digest.Digest) string {
	hex := dgst.Encoded()
	return path.Join(BlobsRoot, dgst.Algorithm().String(), hex[:min(2, len(hex))], hex)
}

func digestDir(dgst digest.Digest) string {
	return path.Join(dgst.Algorithm().String(), dgst.Encoded())
}
