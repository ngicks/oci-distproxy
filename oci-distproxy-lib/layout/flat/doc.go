// Package flat implements the flat export layout as a storage driver of the
// registry.
//
// The layout keeps every file of a store in one directory and every ref in
// one file:
//
//	<store>/
//	  refset.json
//	  <alg>_<hex>
//	  .uploads/<name>/<id>/{data,startedat,hashstates/<alg>/<offset>}
//
// <alg>_<hex> holds every blob: manifests, indexes, configs and layers.
// refset.json is an ocidir.RefSet. Its key refs maps <name>:<tag> and
// <name>@<alg>:<hex> to the content of the OCI image layout directory of
// the ref, the same value the modified-oci layout stores as the two files of
// a ref directory. Its key referrers maps a repository name and a subject
// digest to the referrer digests.
//
// A read needs refset.json and the blob files named by digest only. The
// driver lists no directory of the inner driver on a read, so a plain HTTP
// file server that answers GET for known names can serve a store. The
// upload directories are the only ones the driver lists, on a blob upload.
//
// The driver reads refset.json once, when it is built, and keeps the set in
// memory. Every change of a ref or a referrer rewrites the whole file
// through the atomic PutContent of the inner driver before the change takes
// effect in memory. A change that leaves the set as it is writes nothing.
// Two processes that write one store overwrite each other's changes, so one
// process writes a store.
//
// The registry paths translate as follows:
//
//   - Blob data is <alg>_<hex>.
//   - A layer link reads as the digest when the pool holds the blob and the
//     repository has not deleted it. A write clears the delete mark of the
//     repository. A delete marks the blob deleted for the repository, in
//     memory. The pool file stays.
//   - A revision link reads as the digest of refs["<name>@<digest>"]. A
//     write sets the entry. A delete of the link or of its directory removes
//     the entry.
//   - A tag current link reads as the digest of refs["<name>:<tag>"]. A
//     write sets the entry. A delete of the tag directory removes the entry.
//   - The tag index is dropped. Writes are no-ops and reads find nothing.
//   - The repositories root, the repository and namespace directories, the
//     _manifests directory and the directories below it are synthesized
//     from the ref keys. Each exists while it holds a ref. The catalog of
//     the registry reports a repository by its _manifests directory.
//   - A referrer link reads as the referrer digest while
//     referrers["<name>"]["<subject>"] holds it. The subject and algorithm
//     directories are synthesized from the set. A delete of a referrer,
//     subject or referrers directory removes the entries below it, and an
//     emptied list or map goes as well.
//   - Upload files are .uploads/<name>/<id>/..., for every method.
//   - _layers, the blobs root and its algorithm directories are not listed.
//     Only the offline garbage collector of the registry lists them.
//
// Link reads return exactly the digest text the registry writes. A repeated
// push through the write-once driver therefore finds identical content and
// writes no file of the store.
package flat
