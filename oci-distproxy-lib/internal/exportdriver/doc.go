// Package exportdriver holds the parts that the storage drivers of the
// export layouts share: the delete marks of the layer links, the second pool
// file of a blob uploaded by a non-canonical digest, the translation of the
// errors of the inner driver, the ref directory of a manifest, the upload
// paths and the file infos they synthesize.
//
// The pool of an export layout is its only durable record of the layer
// links. A link is present when the pool holds a file of its digest, so the
// pool may hold the same bytes under several digests and keeps no alias
// bookkeeping.
package exportdriver
