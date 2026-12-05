package modoci_test

import (
	"slices"
	"testing"

	"github.com/opencontainers/go-digest"

	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/internal/registrytest"
	"github.com/ngicks/oci-distproxy/oci-distproxy-lib/layout/registrylayout"
)

// TestReferrersThroughStore runs the referrers index of registrylayout.Store
// on the driver, which is how the server composes them.
func TestReferrersThroughStore(t *testing.T) { forEachStore(t, testReferrersThroughStore) }

func testReferrersThroughStore(t *testing.T, st store) {
	d := newDriverOn(t, st)
	store := registrylayout.New(d)

	subjectImg := registrytest.NewImage(t, "subject")
	subject := digest.Digest(subjectImg.ManifestDigest)
	sha256Ref := digest.FromString("referrer")
	sha512Ref := digest.SHA512.FromString("referrer")

	for _, r := range []digest.Digest{sha256Ref, sha512Ref} {
		if err := store.AddReferrer(t.Context(), name, subject, r); err != nil {
			t.Fatalf("AddReferrer %s: %v", r, err)
		}
	}

	subjectDir := "refs/" + name + "/_referrers/" + subject.Encoded()
	assertFile(t, st, subjectDir+"/"+sha256Ref.Encoded(), sha256Ref.String())
	assertFile(t, st, subjectDir+"/sha512_"+sha512Ref.Encoded(), sha512Ref.String())

	got, err := store.Referrers(t.Context(), name, subject)
	if err != nil {
		t.Fatalf("Referrers: %v", err)
	}

	slices.Sort(got)

	if want := []digest.Digest{sha256Ref, sha512Ref}; !slices.Equal(got, want) {
		t.Errorf("Referrers = %v, want %v", got, want)
	}

	if got, err := store.Referrers(t.Context(), otherName, subject); err != nil || len(got) != 0 {
		t.Errorf("Referrers of another repository = %v, %v, want none", got, err)
	}

	if err := store.RemoveReferrer(t.Context(), name, subject, sha512Ref); err != nil {
		t.Fatalf("RemoveReferrer: %v", err)
	}

	if p := subjectDir + "/sha512_" + sha512Ref.Encoded(); exists(t, st, p) {
		t.Errorf("removed referrer file %s exists", p)
	}

	got, err = store.Referrers(t.Context(), name, subject)
	if err != nil || !slices.Equal(got, []digest.Digest{sha256Ref}) {
		t.Errorf("Referrers after remove = %v, %v, want [%s]", got, err, sha256Ref)
	}
}
