// Package modoci implements the modified-oci export layout as a storage
// driver of the registry.
//
// The driver takes the storage paths of the registry (see
// internal/registrypath) and translates each onto this layout on an inner
// driver:
//
//	<store>/
//	  blobs/<alg>/<hex>
//	  refs/<name>/_tag/<tag>/oci-layout
//	  refs/<name>/_tag/<tag>/index.json
//	  refs/<name>/_<alg>/<hex>/oci-layout
//	  refs/<name>/_<alg>/<hex>/index.json
//	  refs/<name>/_referrers/<subject>/<referrer>
//	  .uploads/<name>/<id>/{data,startedat,hashstates/<alg>/<offset>}
//
// blobs/<alg>/<hex> holds every blob. The pool may hold the same bytes under
// several digests. A blob uploaded by a digest of another algorithm than
// sha256 is stored under that digest and under its sha256 digest, and the
// store keeps no other record of the pair.
//
// Each ref directory is an OCI image layout directory without blobs. Its
// index.json holds one descriptor of the manifest. A tag directory annotates
// it with org.opencontainers.image.ref.name. skopeo reads a ref directory
// with its oci: transport and --src-shared-blob-dir <store>/blobs.
//
// index.json is the commit point of a ref. The driver writes oci-layout
// first and index.json last through the atomic PutContent of the inner
// driver, and a ref exists exactly when its index.json exists.
//
// A referrer file holds the referrer digest as text. Its name and the name
// of its subject directory are the hex of a sha256 digest and <alg>_<hex>
// for any other algorithm.
//
// The registry paths translate as follows:
//
//   - Blob data is blobs/<alg>/<hex>.
//   - A layer link reads as its own digest when the pool holds a file of
//     that digest and the repository has not deleted it. A write clears the
//     delete mark of the repository. A link whose content names another
//     digest comes from an upload by a non-canonical digest. Its write
//     copies the pool file of the content digest to the file of the link
//     digest, unless that file exists, and logs a warning. A delete marks
//     the digest deleted for the repository, in memory. The pool file stays,
//     and the other digest of the same bytes stays present.
//   - A revision link reads as the digest of refs/<name>/_<alg>/<hex>. A
//     write writes the ref directory. A delete of the link or of its
//     directory removes the ref directory.
//   - A tag current link reads as the digest of refs/<name>/_tag/<tag>. A
//     write writes the ref directory. A delete of the tag directory removes
//     the ref directory.
//   - The tag index is dropped. Writes are no-ops and reads find nothing.
//   - The tags directory lists the tags that have an index.json. The
//     revisions directory lists the algorithms that have a ref.
//   - A repository or namespace directory lists the entries of refs/<name>
//     without an underscore, and _manifests while the repository has a ref.
//     The catalog of the registry reports a repository by that entry.
//   - A referrer link is the file refs/<name>/_referrers/<subject>/<referrer>.
//     The subject and algorithm directories of the registry layout are
//     synthesized from the names of these files.
//   - Upload files are .uploads/<name>/<id>/..., for every method.
//   - _layers and its algorithm directories are not listed. Only the
//     offline garbage collector of the registry lists them.
//
// A read of a ref decodes oci-layout and index.json with ocidir.Decode, so
// a ref of an unknown imageLayoutVersion fails the request that reads it
// with an error naming the ref and the version.
//
// Link reads return exactly the digest text the registry writes, except for
// the alias link of an upload by a non-canonical digest. That link reads as
// its own digest, and the registry writes the canonical digest into it. The
// write-once driver accepts such a write onto a link of its own
// non-canonical digest. A repeated push through the write-once driver
// therefore writes no file of the store.
package modoci
