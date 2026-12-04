package registrypath_test

import (
	// go-digest knows sha512 only when the binary links its hash.
	_ "crypto/sha512"
	"testing"

	"github.com/opencontainers/go-digest"

	rp "github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrypath"
)

const (
	hexA = "88d4266fd4e6338d13b845fcf289579d209c897823b9217da3e161936f031589"
	hexB = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	name = "docker.io/library/ubuntu"
	repo = rp.RepositoriesRoot + "/" + name
)

var (
	dgstA      = digest.Digest("sha256:" + hexA)
	dgstB      = digest.Digest("sha256:" + hexB)
	dgstSha512 = digest.SHA512.FromString("sha512 blob")
	hexSha512  = dgstSha512.Encoded()
)

func TestParseRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		path string
		want rp.Path
	}{
		{"/", rp.Path{Kind: rp.KindPrefix, Rest: "/"}},
		{"/docker", rp.Path{Kind: rp.KindPrefix, Rest: "/docker"}},
		{"/docker/registry", rp.Path{Kind: rp.KindPrefix, Rest: "/docker/registry"}},
		{rp.Root, rp.Path{Kind: rp.KindPrefix, Rest: rp.Root}},
		{rp.BlobsRoot, rp.Path{Kind: rp.KindBlobs}},
		{rp.BlobsRoot + "/sha256", rp.Path{Kind: rp.KindBlobAlg, Alg: digest.SHA256}},
		{
			rp.BlobsRoot + "/sha256/88",
			rp.Path{Kind: rp.KindBlobFanout, Alg: digest.SHA256, Fanout: "88"},
		},
		{rp.BlobsRoot + "/sha256/88/" + hexA, rp.Path{Kind: rp.KindBlobDir, Digest: dgstA}},
		{
			rp.BlobsRoot + "/sha256/88/" + hexA + "/data",
			rp.Path{Kind: rp.KindBlobData, Digest: dgstA},
		},
		{
			rp.BlobsRoot + "/sha512/" + hexSha512[:2] + "/" + hexSha512 + "/data",
			rp.Path{Kind: rp.KindBlobData, Digest: dgstSha512},
		},
		{rp.RepositoriesRoot, rp.Path{Kind: rp.KindRepositories}},
		{rp.RepositoriesRoot + "/docker.io", rp.Path{Kind: rp.KindRepository, Name: "docker.io"}},
		{repo, rp.Path{Kind: rp.KindRepository, Name: name}},
		{repo + "/_manifests", rp.Path{Kind: rp.KindManifests, Name: name}},
		{repo + "/_manifests/revisions", rp.Path{Kind: rp.KindRevisions, Name: name}},
		{
			repo + "/_manifests/revisions/sha256",
			rp.Path{Kind: rp.KindRevisionAlg, Name: name, Alg: digest.SHA256},
		},
		{
			repo + "/_manifests/revisions/sha256/" + hexA,
			rp.Path{Kind: rp.KindRevisionDir, Name: name, Digest: dgstA},
		},
		{
			repo + "/_manifests/revisions/sha256/" + hexA + "/link",
			rp.Path{Kind: rp.KindRevisionLink, Name: name, Digest: dgstA},
		},
		{repo + "/_manifests/tags", rp.Path{Kind: rp.KindTags, Name: name}},
		{repo + "/_manifests/tags/24.04", rp.Path{Kind: rp.KindTagDir, Name: name, Tag: "24.04"}},
		{
			repo + "/_manifests/tags/24.04/current",
			rp.Path{Kind: rp.KindTagCurrentDir, Name: name, Tag: "24.04"},
		},
		{
			repo + "/_manifests/tags/24.04/current/link",
			rp.Path{Kind: rp.KindTagCurrentLink, Name: name, Tag: "24.04"},
		},
		{
			repo + "/_manifests/tags/_uploads/current/link",
			rp.Path{Kind: rp.KindTagCurrentLink, Name: name, Tag: "_uploads"},
		},
		{
			repo + "/_manifests/tags/v1/index",
			rp.Path{Kind: rp.KindTagIndex, Name: name, Tag: "v1", Rest: "index"},
		},
		{
			repo + "/_manifests/tags/v1/index/sha256/" + hexA + "/link",
			rp.Path{
				Kind: rp.KindTagIndex, Name: name, Tag: "v1",
				Rest: "index/sha256/" + hexA + "/link",
			},
		},
		{repo + "/_layers", rp.Path{Kind: rp.KindLayers, Name: name}},
		{
			repo + "/_layers/sha256",
			rp.Path{Kind: rp.KindLayerAlg, Name: name, Alg: digest.SHA256},
		},
		{
			repo + "/_layers/sha256/" + hexA,
			rp.Path{Kind: rp.KindLayerDir, Name: name, Digest: dgstA},
		},
		{
			repo + "/_layers/sha256/" + hexA + "/link",
			rp.Path{Kind: rp.KindLayerLink, Name: name, Digest: dgstA},
		},
		{
			repo + "/_layers/sha512/" + hexSha512 + "/link",
			rp.Path{Kind: rp.KindLayerLink, Name: name, Digest: dgstSha512},
		},
		{repo + "/_uploads", rp.Path{Kind: rp.KindUploads, Name: name}},
		{repo + "/_uploads/id", rp.Path{Kind: rp.KindUpload, Name: name, UploadId: "id"}},
		{
			repo + "/_uploads/id/data",
			rp.Path{Kind: rp.KindUpload, Name: name, UploadId: "id", Rest: "data"},
		},
		{
			repo + "/_uploads/id/hashstates/sha256/0",
			rp.Path{Kind: rp.KindUpload, Name: name, UploadId: "id", Rest: "hashstates/sha256/0"},
		},
		{repo + "/_referrers", rp.Path{Kind: rp.KindReferrers, Name: name}},
		{
			repo + "/_referrers/sha256",
			rp.Path{Kind: rp.KindReferrerSubjectAlg, Name: name, Alg: digest.SHA256},
		},
		{
			repo + "/_referrers/sha256/" + hexA,
			rp.Path{Kind: rp.KindReferrerSubject, Name: name, Subject: dgstA},
		},
		{
			repo + "/_referrers/sha256/" + hexA + "/sha256",
			rp.Path{Kind: rp.KindReferrerAlg, Name: name, Subject: dgstA, Alg: digest.SHA256},
		},
		{
			repo + "/_referrers/sha256/" + hexA + "/sha256/" + hexB,
			rp.Path{Kind: rp.KindReferrerDir, Name: name, Subject: dgstA, Digest: dgstB},
		},
		{
			repo + "/_referrers/sha256/" + hexA + "/sha256/" + hexB + "/link",
			rp.Path{Kind: rp.KindReferrerLink, Name: name, Subject: dgstA, Digest: dgstB},
		},
		{
			repo + "/_other/x",
			rp.Path{Kind: rp.KindRepositoryOther, Name: name, Rest: "_other/x"},
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got := rp.Parse(tc.path)
			if got != tc.want {
				t.Errorf("Parse = %+v, want %+v", got, tc.want)
			}

			if s := tc.want.String(); s != tc.path {
				t.Errorf("String = %q, want %q", s, tc.path)
			}
		})
	}
}

func TestParseUnknown(t *testing.T) {
	for _, p := range []string{
		"",
		"docker/registry/v2/blobs",
		"/docker/registry/v2/other",
		"/docker/registry/v2/blobs/",
		"/docker/registry/v2/blobs/nope",
		"/docker/registry/v2/blobs/sha256/8",
		"/docker/registry/v2/blobs/sha256/00/" + hexA,
		"/docker/registry/v2/blobs/sha256/88/" + hexA + "/other",
		"/docker/registry/v2/blobs/sha256/88/abcd",
		rp.RepositoriesRoot + "/_manifests",
		repo + "/../x",
		repo + "//_manifests",
		repo + "/_manifests/other",
		repo + "/_manifests/revisions/sha256/abcd",
		repo + "/_manifests/revisions/sha256/" + hexA + "/other",
		repo + "/_manifests/tags/v1/other",
		repo + "/_manifests/tags/v1/current/other",
		repo + "/_layers/md5",
		repo + "/_referrers/sha256/" + hexA + "/sha256/abcd",
	} {
		if got := rp.Parse(p); got.Kind != rp.KindUnknown {
			t.Errorf("Parse(%q) = %+v, want KindUnknown", p, got)
		}
	}
}

func TestIsUpload(t *testing.T) {
	for p, want := range map[string]bool{
		repo + "/_uploads":                              true,
		repo + "/_uploads/id/data":                      true,
		repo + "/_manifests/tags/_uploads/current/link": false,
		repo + "/_layers/sha256/" + hexA + "/link":      false,
		rp.BlobsRoot + "/sha256/88/" + hexA + "/data":   false,
	} {
		if got := rp.IsUpload(p); got != want {
			t.Errorf("IsUpload(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestIsBlobData(t *testing.T) {
	for p, want := range map[string]bool{
		rp.BlobsRoot + "/sha256/88/" + hexA + "/data": true,
		rp.BlobsRoot + "/sha256/88/" + hexA:           false,
		repo + "/_uploads/id/data":                    false,
	} {
		if got := rp.IsBlobData(p); got != want {
			t.Errorf("IsBlobData(%q) = %v, want %v", p, got, want)
		}
	}
}
