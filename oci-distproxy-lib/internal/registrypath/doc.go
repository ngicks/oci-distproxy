// Package registrypath parses and builds the storage paths of the reference
// distribution registry (distribution/v3 v3.1.2), together with the referrers
// index that registrylayout.Store keeps beside them.
//
// The table lists every storage driver call of the registry and of the
// packages of this module that store through registry paths. A driver that
// maps the registry paths onto another layout has to answer each row. A
// caller without a package is in registry/storage of distribution/v3 v3.1.2.
// "GC" marks a call that only the offline garbage collector makes.
//
// | Method | Path kind | Caller | Request |
// | --- | --- | --- | --- |
// | Stat | blob data | blobstore.go:74 blobStore.Put | manifest PUT |
// | PutContent | blob data | blobstore.go:92 blobStore.Put | manifest PUT |
// | Walk | blobs root | blobstore.go:101 Enumerate | GC |
// | PutContent | layer link | blobstore.go:139 link, linkedblobstore.go:327 | upload PUT, mount |
// | PutContent | layer link of an alias | blobwriter.go:77 Commit | upload PUT, other alg |
// | PutContent | revision link | linkedblobstore.go:85 Put | manifest PUT |
// | PutContent | tag index link | tagstore.go:80 Tag | manifest PUT by tag |
// | PutContent | tag current link | tagstore.go:85 Tag | manifest PUT by tag |
// | GetContent | layer link | blobstore.go:148, linkedblobstore.go:369 | blob HEAD, GET, DELETE |
// | GetContent | layer link | blobstore.go:148, linkedblobstore.go:369 | manifest PUT, mount |
// | GetContent | revision link | blobstore.go:148, linkedblobstore.go:369 | manifest HEAD, GET |
// | GetContent | revision link | blobstore.go:148, linkedblobstore.go:369 | index PUT, DELETE |
// | GetContent | tag current link | tagstore.go:98 Get | manifest GET by tag |
// | GetContent | tag current link | tagstore.go:180 Lookup | manifest DELETE |
// | GetContent | tag index link | tagstore.go:231 ManifestDigests | GC |
// | Stat | blob data | blobstore.go:178 blobStatter.Stat | every blob read |
// | RedirectURL | blob data | blobserver.go:38 | disabled by the server |
// | Reader | blob data | filereader.go:120, blobserver.go | blob GET |
// | Reader | blob data | io.go:16, blobstore.go:33 Get | manifest GET |
// | Writer | upload data | linkedblobstore.go:305 | upload POST, PATCH, PUT |
// | PutContent | upload startedat | linkedblobstore.go:168 Create | upload POST |
// | GetContent | upload startedat | linkedblobstore.go:186 Resume | upload PATCH, PUT |
// | List | upload hashstates/<alg> | blobwriter_resumable.go:91 | upload PATCH, PUT |
// | GetContent | upload hash state | blobwriter_resumable.go:55 | upload PATCH, PUT |
// | PutContent | upload hash state | blobwriter_resumable.go:141 | upload PATCH, PUT |
// | Stat | upload data | blobwriter.go:181, 322, 383 | upload PUT |
// | Reader | upload data | blobwriter.go:397 | upload PUT |
// | Stat | blob data | blobwriter.go:303 moveBlob | upload PUT |
// | PutContent | blob data, empty | blobwriter.go:331 moveBlob | upload PUT |
// | Move | upload data to blob data | blobwriter.go:345 moveBlob | upload PUT |
// | Delete | upload directory | blobwriter.go:363 | upload PUT, DELETE |
// | Delete | layer link | linkedblobstore.go:402 Clear | blob DELETE |
// | Delete | revision link | linkedblobstore.go:402 Clear | manifest DELETE |
// | List | tags directory | tagstore.go:43 All, from Lookup | manifest DELETE |
// | Delete | tag directory | tagstore.go:124 Untag | manifest DELETE |
// | Walk | tags directory | tagstore.go:269 List, handleTag | tags list |
// | Walk | repositories root | catalog.go:38, handleRepository | catalog |
// | Walk | repositories root | catalog.go:77 Enumerate | GC |
// | Delete | repository directory | catalog.go:91 Remove | none |
// | Walk | _layers, revisions | linkedblobstore.go:236 Enumerate | GC |
// | Delete, Stat | blob, revision, tag index | vacuum.go | GC |
// | Delete | _manifests, _layers, _uploads | vacuum.go | GC |
// | Walk, Delete | repositories, uploads | purgeuploads.go | disabled by the server |
// | Stat | / | handlers/app.go:400 | health check, off |
// | PutContent | referrer link | registrylayout AddReferrer | manifest PUT |
// | GetContent | referrer link | registrylayout AddReferrer | manifest PUT |
// | Delete | referrer directory | registrylayout RemoveReferrer | manifest DELETE |
// | List | referrer subject, alg | registrylayout Referrers | referrers GET |
// | GetContent | referrer link | registrylayout Referrers | referrers GET |
// | Stat | revision link | registrylayout ReadManifest | referrers GET, DELETE |
// | GetContent | blob data | registrylayout ReadManifest | referrers GET, DELETE |
// | Stat | revision link | registrylayout ReadManifestLimited | signatures GET |
// | Stat, Reader | blob data | registrylayout ReadManifestLimited | signatures GET |
// | Stat | layer link | registrylayout ReadBlob | signatures GET |
// | Stat, Reader | blob data | registrylayout ReadBlob | signatures GET |
// | GetContent | tag current link | registrylayout ResolveTag | manifest PUT, write-once |
// | GetContent, Stat | every write target | writeonce driver | every write, write-once |
//
// A driver whose Walk delegates to storagedriver.WalkFallback serves Walk
// with List on each directory and Stat on each entry. The tags list and the
// catalog therefore also Stat the tag directories, the repository and
// namespace directories and the _manifests directory of each repository.
// The catalog reports a repository by its _manifests directory and skips
// every other directory whose name starts with an underscore. The tags list
// skips the inside of each tag directory.
//
// The registry reads the tag index only in ManifestDigests, which only the
// offline garbage collector calls.
package registrypath
