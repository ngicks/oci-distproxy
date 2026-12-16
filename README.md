# oci-distproxy

oci-distproxy serves a prepared image store as a catch-all OCI registry from a single binary.
The binary embeds the reference distribution registry `github.com/distribution/distribution/v3` as a library.
A store is a directory, a directory of another node over ssh, a tar file, a plain HTTP file server or an S3-compatible bucket, and it holds one of three layouts.
The server reads a file server store read-only by default and writes a flat store to it with `--url-write`.
The server never contacts an upstream registry.

## Status

Available today:

- `oci-distproxy serve` serves a store of the layout `registry`, `modified-oci` or `flat` over plain HTTP.
- The server reads an export store from a tar file or from a plain HTTP file server.
- `--url-write` writes a flat store to a plain HTTP file server.
- `--s3-bucket` serves a store of every layout from an S3-compatible bucket.
- `--ssh <host>[:<dir>]` opens a store directory of another node over ssh and SFTP.
- The referrers API, write-once and read-only work on every layout.
- `oci-distproxy prune` cleans up what an interrupted push left in an export store in a directory or a bucket.
- `oci-distproxy podman -- <podman command>` runs podman against a store through an in-process server on a random port.
- `oci-distproxy podman pull` loads images of a store into podman, and `oci-distproxy podman push` stores a podman image.
- `oci-distproxy podman push` and `oci-distproxy podman pull` use a staged store when no store is named. `staged.dir` names its directory, and the user cache directory holds it by default.
- `oci-distproxy scp pull` and `oci-distproxy scp push` copy podman images between this node and another node over ssh.
- Every process that uses a store directory holds its lock, and `oci-distproxy store hold` holds that lock for another program.
- `oci-distproxy skopeo copy` copies images and their referrers from or to a store with skopeo.
- `oci-distproxy gpg sign` signs images of a store with a GnuPG key, and `oci-distproxy gpg verify` checks their signatures.
- `oci-distproxy podman pull --verify` makes podman check those signatures during a pull.
- `oci-distproxy oras` runs oras against a store by real refs. `oci-distproxy oras cp` copies images with their referrers from a store or a remote registry.
- The OCI distribution-spec conformance suite v1.1.1 passes all four categories on every store kind and layout pair.

## Quick start

Build the binary. The two Go modules need a local `go.work`, and `just work` creates it.

```sh
just work
cd oci-distproxy-cli
go build -o ~/.local/bin/oci-distproxy ./cmd/oci-distproxy
```

`oci-distproxy version` prints the module version of the binary. A binary built in a checkout prints the vcs revision, with `+dirty` for a modified tree.

Serve a store directory. `serve` creates the directory when it is missing. The address `127.0.0.1:0` picks a random port, and the server prints the chosen address on stderr.
The server speaks plain HTTP. Push a multi-arch image with skopeo, and pull it back with skopeo or podman:

```sh
oci-distproxy serve --dir ./store --addr 127.0.0.1:5000
# listening on 127.0.0.1:5000
skopeo copy --all --preserve-digests --dest-tls-verify=false \
  docker://docker.io/library/busybox:1.37.0 \
  docker://127.0.0.1:5000/docker.io/library/busybox:1.37.0
skopeo copy --all --preserve-digests --src-tls-verify=false \
  docker://127.0.0.1:5000/docker.io/library/busybox:1.37.0 oci:./out:1.37.0
podman pull --tls-verify=false 127.0.0.1:5000/docker.io/library/busybox:1.37.0
```

A copy between two running servers takes both `--src-tls-verify=false` and `--dest-tls-verify=false`.

## Catch-all naming

The first component of a repository name is the registry host of the original image.
The image `docker.io/library/ubuntu:24.04` lives at `<addr>/docker.io/library/ubuntu:24.04`.
One server holds images of any number of registries side by side. A request for a missing image returns 404.

A registry host with a port appears under an alias. A client accepts a port only in the registry host of a ref, and the catch-all name holds the original registry as a path component.
The alias replaces the colon with an underscore: `registry.corp:5000` becomes `registry.corp_5000`.
A direct client uses the alias, as in `skopeo copy --dest-tls-verify=false docker://registry.corp:5000/team/app:v1 docker://<addr>/registry.corp_5000/team/app:v1`.
The store and `refset.json` show the alias. No host name contains an underscore, so the alias names no other registry.
A first component of the form `<name>_<port>` always reads as an alias. A repository `team_1/app` without a registry host therefore counts as `team:1/app`.
A registry host given as an IPv6 address has no alias.

## Stores

Exactly one of these options locates the store:

- `--dir <path>` names a store directory.
- `--ssh <host>[:<dir>]` names a store directory of another node over ssh. See [SSH stores](#ssh-stores).
- `--tar <file>` names a tar file that holds an export store. See [Tar stores](#tar-stores).
- `--url <base>` names the base URL of a flat store on a plain HTTP file server. See [HTTP file servers](#http-file-servers).
- `--s3-bucket <bucket>` names an S3-compatible bucket, and `--s3-prefix` names the key prefix of the store. See [S3 stores](#s3-stores).

`--layout` names the layout of the store. The default is `registry`.

| Layout | Class | Directory | Directory over ssh | S3 bucket | Tar file | HTTP file server |
| --- | --- | --- | --- | --- | --- | --- |
| `registry` | durable | read-write | read-write | read-write | no | no |
| `modified-oci` | export | read-write | read-write | read-write | read-only | no |
| `flat` | export | read-write | read-write | read-write | read-only | read-only, or read-write with `--url-write` |

The server detects the layout a store holds and refuses to start when it differs from `--layout`.
The error reads `store directory "./flat" holds the layout "flat" and the configured layout is "modified-oci": set --layout flat`.
A bucket appears as `s3 bucket "images" prefix "stores/f"` in the same message.

### registry

The store follows the layout of the reference registry's filesystem storage driver.
oci-distproxy adds one directory per repository, `_referrers`, for the referrers index.

```text
<store>/docker/registry/v2/
├── blobs/sha256/<first 2 hex>/<hex>/data
└── repositories/<name>/
    ├── _layers/sha256/<hex>/link
    ├── _manifests/revisions/sha256/<hex>/link
    ├── _manifests/tags/<tag>/{current/link,index/sha256/<hex>/link}
    ├── _uploads/
    └── _referrers/<alg>/<subject hex>/<alg>/<referrer hex>/link
```

Each `link` file holds a digest. The registry catalog skips directories that start with an underscore, so `_referrers` stays out of `/v2/_catalog`.
The unmodified reference registry v3.1.2 reads a store written by oci-distproxy and serves the same digests.
It has no referrers API and answers `/v2/<name>/referrers/<digest>` with 404.

### modified-oci

Every ref is a standard OCI image layout directory without blobs. All refs share one blob directory.

```text
<store>/
├── blobs/<alg>/<hex>
├── refs/<name>/
│   ├── _tag/<tag>/{oci-layout,index.json}
│   ├── _sha256/<hex>/{oci-layout,index.json}
│   └── _referrers/<subject hex>/<referrer hex>
└── .uploads/
```

Each `index.json` holds exactly one descriptor. A tag directory annotates it with `org.opencontainers.image.ref.name`.
A referrer file holds the referrer digest as text.
skopeo reads a ref directory directly with its `oci:` transport, and no server is needed. A `_sha256/<hex>` directory works the same way.

```sh
skopeo copy --src-shared-blob-dir ./store/blobs \
  oci:./store/refs/docker.io/library/busybox/_tag/1.38.0 dir:./out
```

### flat

The flat layout keeps every file in one directory: the index file `refset.json`, one file `<alg>_<hex>` per blob, and `.uploads/`.
Manifests, indexes, configs and layers are all blobs.
`refset.json` maps each ref to the folded content of a `modified-oci` ref directory under `refs`.
It maps a repository name and a subject digest to the referrer digests under `referrers`. A ref is `<name>:<tag>` or `<name>@<digest>`.

```json
{
  "refs": { "docker.io/library/busybox:1.38.0": { "oci-layout": { "imageLayoutVersion": "1.0.0" }, "index.json": { "schemaVersion": 2, "manifests": ["..."] } } },
  "referrers": { "docker.io/library/busybox": { "sha256:a462...": ["sha256:0a75..."] } }
}
```

The server reads `refset.json` once at start and rewrites the whole file on every change of a ref or a referrer. An unknown top-level key produces the warning `warning: ocidir: unknown key in refset.json: "futureKey"`, and the server starts.

## Store directory lock

Every process that uses a store directory holds a lock on it while the store is open.
A process that reads takes a shared lock, and a process that writes takes an exclusive lock.
Many readers run together. A writer runs alone.

- `serve`, `prune`, `gpg sign`, `gpg verify`, `scp` and every wrapper of podman, skopeo and oras take the lock.
- The lock is `flock(2)` on the directory itself. No lock file enters the store.
- A process that finds the lock taken prints one note that names the directory on standard error and waits. An interrupt ends the wait. A wrapper and `store hold` then exit with 125. `serve` and `prune` then exit with 1.
- `skopeo copy` and `oras cp` lock their two store directories in the order of their paths. Two copies in opposite directions therefore both finish. A copy locks a destination directory that it creates after its source. Two copies in opposite directions can then wait for each other until an interrupt.
- The path order covers local store directories only. A copy with an ssh side locks its source first.
- A copy waits for its own lock until an interrupt when its source and its destination are two mounts of one directory or two other paths that the wrapper cannot recognise as one directory.
- The wrapper compares two ssh stores by the host as written and by the cleaned directory. Only the far node resolves a relative directory, a symlink or a second name of the host such as `user@host` for `host`. The wrapper does not recognise such a pair as one store.
- The wrapper does not recognise the host alone and the host with the path of the far staged store as one store. It does not recognise an ssh store of this node and a store directory of this node as one store either.
- Tar, URL and S3 stores take no lock. An ssh store takes the lock of the store directory on the far node. The far oci-distproxy holds that lock until the store closes. See [SSH stores](#ssh-stores).
- The lock works on Linux and macOS. flock on a directory over NFS depends on the server.

`oci-distproxy store hold` takes the lock and holds it for another program.

```sh
$ oci-distproxy store hold --dir ./store
{"version":"v0.1.0","dir":"/home/user/store"}
```

- It prints one line of JSON on standard output once it holds the lock. The line holds the output of `oci-distproxy version` and the absolute store directory.
- It holds the lock until its standard input reaches end of file or an interrupt arrives, and then exits with 0.
- The end of file of its standard input also ends a wait for the lock. It then exits with 125.
- It takes the exclusive lock. `--read-only` takes the shared lock.
- Without a store flag it holds the staged store. See [Staged store](#staged-store). It creates a missing directory unless `--read-only` is set.
- It refuses a tar, URL, S3 or ssh store. A failure exits with 125.

## Export layouts are not durable forms

`modified-oci` and `flat` are export forms. Use `registry` for a store that must survive interrupted pushes and restarts in every detail.

- Push bookkeeping lives in memory. Uploads in progress do not survive a restart.
- Blob presence comes from the shared pool. Any stored blob counts as present in every repository, also after a restart. A repeated push therefore uploads only the missing blobs.
- The server stores a blob uploaded by a non-sha256 digest under that digest and under its sha256 digest, and it logs a warning.
- A blob delete through one repository is an in-memory mark. The pool file stays, and a restart forgets the mark.
- One process writes a store. Two writers overwrite each other's changes.
- The server refuses a ref whose `imageLayoutVersion` it does not know. A flat store then fails at start with an error that names the ref and the version. A `modified-oci` store fails the request that reads the ref.
- An interrupted push leaves blobs that no ref reaches. `oci-distproxy prune` removes them.

## SSH stores

`--ssh <host>[:<dir>]` opens a store directory of another node over ssh.
The registry server runs on this node and reads and writes the far directory over SFTP. Nothing is mounted.

```sh
oci-distproxy podman push --ssh build-host:oci-store docker.io/example/app:v1
oci-distproxy podman pull --ssh build-host:oci-store docker.io/example/app:v1
```

Every command with store flags takes `--ssh`. `skopeo copy` and `oras cp` take `--src-ssh` and `--dest-ssh`.
`prune` and `store hold` refuse an ssh store.

Two ssh commands carry each ssh store:

1. `ssh <host> <command>` runs the oci-distproxy of the far node. It takes the lock of the far directory and prints the absolute directory. It creates a missing directory for a store that takes writes. It holds the lock until the store closes.
2. `ssh -s <host> sftp` starts the SFTP subsystem of the far node. The store reads and writes the far directory through it.

The wrapper runs the `ssh` command of the system and passes it no option other than `-s`.
Every setting of `~/.ssh/config` therefore applies, such as `User`, `Port`, `IdentityFile` and `ProxyJump`.

### Location

- The first colon splits the host from the directory. `build-host:/srv/oci-store` names an absolute directory.
- A relative directory starts at the login directory of the far user. `build-host:oci-store` names `oci-store` in that directory.
- The far node does not expand `~`. `build-host:~/oci-store` names a directory `~` inside the login directory. Write `build-host:oci-store` instead.
- `--ssh build-host` without a directory names the staged store of the far node. See [Staged store](#staged-store). The staged store has the layout `registry`. Another layout needs a directory.
- Write the host as ssh takes it, such as a `Host` of `~/.ssh/config` or `user@build-host`.
- `--ssh` takes no `ssh://` URL and no port. `ssh://build-host/srv` names the host `ssh`. Put a port into a `Host` entry of `~/.ssh/config`.
- A bracketed IPv6 address fails. Give the address a `Host` alias in `~/.ssh/config`.
- A host that starts with `-` fails. An empty directory after the colon fails.

### Far node

The far node needs these parts:

- oci-distproxy of the same version as this node. The two nodes talk through hidden commands of oci-distproxy, and these commands may change between versions. A far oci-distproxy without them fails with an error that names it too old.
- The SFTP subsystem in the sshd of the far node, such as `Subsystem sftp internal-sftp` in `sshd_config`.
- podman for `scp`. An ssh store alone needs no far podman.

The far oci-distproxy uses its staged store or the directory that `--ssh` names. It ignores the store settings of its own config file and environment, such as `store.dir`.
The `staged.dir` of the far node names its staged store. See [Staged store](#staged-store). `--ssh <host>:<dir>` ignores it.
Its other settings apply, such as `podman.bin` and `podman.verify`.
Files and directories that the store creates get the modes of the umask of the far SFTP server.

### Programs

- `--ssh-bin` or `ssh.bin` names the ssh executable of this node. The default is `ssh` from `PATH`.
- `--remote-bin` or `scp.remote_bin` names the oci-distproxy executable of the far node. The default is `oci-distproxy`.
- The login shell of the far user looks up a `--remote-bin` without a slash in its `PATH`. A relative path starts at the login directory of the far user.

```sh
oci-distproxy podman pull --ssh build-host:oci-store --remote-bin bin/oci-distproxy docker.io/example/app:v1
```

### Failures and interrupts

- A store that does not open is a failure of the wrapper. A wrapper exits with 125. `serve` exits with 1.
- ssh prints its own messages above the error of the wrapper.
- An interrupt from the terminal ends both ssh commands together with the wrapper. sshd sends no signal to the far oci-distproxy. The far oci-distproxy ends when its connection closes and releases the lock.
- The exit code after an interrupt is the same as for a local store.

A far node without oci-distproxy and a far node without the SFTP subsystem fail as follows:

```text
error: podman: start session: store hold on build-host: the far node build-host has no executable oci-distproxy "oci-distproxy" (exit status 127): install oci-distproxy there or set --remote-bin or scp.remote_bin
subsystem request failed on channel 0
error: podman: start session: sftp session on build-host: no SFTP session (exit status 255): the far node may have no SFTP subsystem: EOF
```

## S3 stores

A bucket holds a store of any layout below a key prefix. Several stores share one bucket under different prefixes.

```sh
export AWS_ACCESS_KEY_ID=<key id> AWS_SECRET_ACCESS_KEY=<secret>
oci-distproxy serve --s3-bucket images --s3-prefix stores/f \
  --s3-endpoint http://127.0.0.1:7070 --s3-path-style --layout flat --addr 127.0.0.1:5000
```

The credentials come from the default credential chain of the AWS SDK only.
The chain reads `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN`, the shared credentials file selected by `AWS_PROFILE` and `AWS_SHARED_CREDENTIALS_FILE`, or an instance role.
No config key, flag or `OCI_DISTPROXY_` variable holds a credential. Error messages and `oci-distproxy config` never show one.

- `--s3-endpoint` names an S3-compatible service with an `http://` or `https://` URL of a host and an optional port. A path, a query or user info fails. `http` turns TLS off. Without an endpoint the server talks to AWS S3.
- `--s3-region` names the region. AWS S3 requires it. With an endpoint the region defaults to `us-east-1`.
- `--s3-path-style` puts the bucket in the URL path. Most S3-compatible services need it.
- `--s3-prefix` ignores leading, trailing and repeated slashes and rejects the segments `.` and `..`. An empty prefix stores at the bucket root.
- An S3 option without `--s3-bucket` fails with `--s3-prefix is set without --s3-bucket: set --s3-bucket to use an s3 store`.

The server checks the bucket once at start. These messages follow the prefix `s3driver:` for the four common failures:

```text
bucket "nosuchbucket" does not exist at endpoint http://127.0.0.1:7070: NoSuchBucket: ...
access to bucket "images" at endpoint http://127.0.0.1:7070 denied: check the credentials: SignatureDoesNotMatch: ...
no credentials for bucket "images" at endpoint http://127.0.0.1:7070: the AWS default chain found none in the environment, the shared credentials file or an instance role: ...
cannot reach endpoint http://127.0.0.1:1 for bucket "images": RequestError: send request failed ...
```

The keys below a prefix mirror the files of a store directory.
A flat store at the prefix `stores/f` has the keys `stores/f/refset.json` and `stores/f/sha256_<hex>`.
A `modified-oci` store has `blobs/` and `refs/` below its prefix, and a `registry` store has `docker/registry/v2/`.
A flat prefix therefore works as a static website, and `--url` serves it to readers without S3 credentials.
Point `--url` at the static hosting URL of the prefix or at any file server with the same files. This example serves the backend directory of a local S3 service:

```sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory <bucket directory>/stores/f
oci-distproxy serve --url http://127.0.0.1:8080/ --layout flat --addr 127.0.0.1:5001
```

The data of an unfinished upload is an incomplete multipart upload. No listing shows it, and `prune` cannot remove it.
Give the bucket a lifecycle rule that aborts incomplete multipart uploads:

```json
{
  "Rules": [{
    "ID": "abort-incomplete-uploads", "Status": "Enabled", "Filter": { "Prefix": "stores/" },
    "AbortIncompleteMultipartUpload": { "DaysAfterInitiation": 1 }
  }]
}
```

A bucket store differs from a directory store in these points:

- After the last tag of a repository is deleted, the tags list of a `modified-oci` store answers 404 on a bucket. A directory answers 200 with no tags.
- A finished upload leaves nothing under `.uploads` on a bucket. An unfinished one leaves its small files there for `prune` and its data in the multipart upload.
- A blob uploaded by a non-sha256 digest costs more. The server reads the blob back, uploads it under a temporary key and moves it into place with a server-side copy.
- No read-only wrapper exists for a bucket. `--read-only` relies on the registry to reject writes with 405. The server sends no write request at start or on reads.

The server ignores keys outside the path alphabet `[A-Za-z0-9._-]` of the registry. Keys with a space or `+` from other S3 clients stay invisible, and `prune` leaves them alone.
The driver is the `s3-aws` storage driver of the reference registry on the AWS SDK for Go v1. oci-distproxy wraps it with an exact `Stat`. The key `refset.json` therefore never makes `refs` look like a directory.

## HTTP file servers

A flat store needs no directory listing, so any static file server can host it.
Without `--url-write` the server sends only `GET` and `HEAD` requests for known names. At start it probes the layout markers `/docker/registry/v2`, `/refs`, `/blobs` and `/refset.json` with `HEAD`.
The file server answers `GET` and `HEAD` for existing files with 200 and a missing name with 404 or 410. Any other status fails the request. Range support is optional. oci-distproxy discards the unwanted prefix when a server ignores `Range`.

```sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory ./flat-store
oci-distproxy serve --url http://127.0.0.1:8080/ --layout flat --addr 127.0.0.1:5000
```

A push to this server fails with HTTP 405, and skopeo reports `StatusCode: 405, "Method not allowed\n"`.
The `modified-oci` and `registry` layouts do not run on a file server, because they list directories.
`--url` accepts `http` and `https`. A URL without a host fails with `not a valid url: want http://<host>/<path> or https://<host>/<path>`. User info in the URL is sent as basic authentication. Error messages never show it, and `oci-distproxy config` masks the password and the query.

### Writing a flat store to a file server

`--url-write` publishes pushed images to the file server. Serve the result later without `--url-write`:

```sh
oci-distproxy serve --url http://127.0.0.1:8080/ --layout flat --url-write --addr 127.0.0.1:5000
skopeo copy --all --preserve-digests --dest-tls-verify=false \
  docker://docker.io/library/busybox:1.37.0 \
  docker://127.0.0.1:5000/docker.io/library/busybox:1.37.0
oci-distproxy serve --url http://127.0.0.1:8080/ --layout flat --addr 127.0.0.1:5000
```

The file server then holds only `refset.json` and `<alg>_<hex>` files.
Uploads in progress stay in a local stage directory. Each finished blob and each new `refset.json` go to the file server with one `PUT`. After each `PUT` the server checks the stored size with `HEAD`.
The file server must answer `GET`, `HEAD` and `PUT` on file names. A `PUT` answers 200, 201 or 204. The file server needs no listing, no rename, no append and no `DELETE`.

- Without `--stage-dir` the server creates a new `oci-distproxy-stage-*` directory under the system temp directory for each run and removes it when it stops.
- `--stage-dir <dir>` names a stage directory the server creates when missing and never removes. At start the server removes the `.uploads` directory inside it, because uploads never survive a restart.
- The stage directory needs room for the largest layer. Run one server per stage directory.
- `--read-only` with `--url-write` rejects writes with 405 and creates no stage directory.
- A blob delete through the registry API is an in-memory mark, and the server sends no `DELETE`. Blobs that nothing references stay on the file server, and `prune` cannot run there.

Use a file server whose `PUT` writes a temporary file and renames it into place.
A file server that writes in place can expose a partial file to readers or keep one after a broken transfer.
The size check catches a stored size that differs from the sent size. The push then fails with HTTP 500, and the server log names the file and both sizes:

```text
httpdriver: put "/sha256_<hex>": PUT http://127.0.0.1:8080/sha256_<hex>: file server stored 1113081 bytes, sent 2226163 bytes
```

The server then sends one `DELETE` for the blob and ignores a refusal. A file server that refuses it keeps the truncated blob, and the registry treats that file as stored. Remove it by hand.
The server keeps a truncated `refset.json`, and the next start fails to decode it.

## Tar stores

`--tar` serves a `modified-oci` or `flat` store from a tar file whose root is the store root.
The store is read-only, and `--layout` is required.

```sh
tar -C ./store -cf store.tar .
oci-distproxy serve --tar store.tar --layout flat --addr 127.0.0.1:5000
```

The archive must contain entries for its directories, as the `tar` command above produces. An archive without directory entries is not supported at present.

## Write-once and read-only

Write-once is on by default. Turn it off with `--write-once=false`.

- A push of content the repository already holds succeeds. The server rewrites no file.
- A manifest push by tag fails with HTTP 409 and the error code `DENIED` when the tag already points at another digest.
- The check applies per repository. The same tag name in another repository is independent.
- Deletes stay allowed. Deleting a manifest by digest also removes the tags that point at it, and those tags then accept new content.

The error message reads `write-once: tag 1.38.0 points at sha256:a462..., refusing sha256:73aa...` with full digests.
skopeo 1.25 with `--all --preserve-digests` hides the 409 of an index push. It reports `Manifest list was edited, but we cannot modify it: "Instructed to preserve digests"`. Run skopeo with `--debug` to see the `denied: write-once: ...` message.

`--read-only` rejects every write with HTTP 405. The server also wraps a store directory in a read-only filesystem. It creates no store directory, so a missing one is an error.
A bucket store has no such wrapper. See [S3 stores](#s3-stores).

## Referrers API

`GET /v2/<name>/referrers/<digest>` returns an OCI image index of the manifests that name `<digest>` in their `subject` field.
The `artifactType` query parameter filters the list, and the response then carries `OCI-Filters-Applied: artifactType`.
The API works on every store and layout.

- A successful manifest push whose body has a `subject` field adds an entry. The response carries the `OCI-Subject` header.
- Deleting such a manifest by digest removes its entry.
- The server builds the index only from manifest pushes it receives. Referrers recorded only under a `sha256-<hex>` fallback tag are not listed. Manifests written into a `registry` store by another registry are not listed either.

## Prune

An interrupted push leaves files in an export store that no image uses.
`oci-distproxy prune` lists pool blobs that no ref reaches, upload leftovers under `.uploads` and the temporary files of interrupted writes.
It ignores anything under `.uploads` that is not an upload file. A blob counts as reachable from every ref and every recorded referrer.

```sh
$ oci-distproxy prune --s3-bucket images --s3-prefix stores/f --s3-endpoint http://127.0.0.1:7070 --s3-path-style --layout flat
floating blob   sha256_b65199f1264049d44652fea431c55bfa0380c54c0eea19ba03d9c862e5735a47     1000 B (1000 bytes)
floating blob   sha256_dc0082993069caf0eb9a53c4ee643aa5c2b53c5276543822a1bf35ee53800fca     1000 B (1000 bytes)
upload          .uploads/docker.io/e2e/floating/01a2441b-.../hashstates/sha256/0            108 B (108 bytes)
upload          .uploads/docker.io/e2e/floating/01a2441b-.../startedat                      20 B (20 bytes)
would remove 4 files, 2.1 KiB (2128 bytes); run again with --yes to remove them
```

The report changes nothing. With `--yes` prune removes the listed files and the empty directories that finished uploads leave under `.uploads`.
The summary line then reads `removed 4 files, 2.1 KiB (2128 bytes)`. A clean store reports `nothing to remove`. `--yes` is a flag only. No config key or environment variable sets it.

Prune works offline. Stop every server on the store before running it, because a blob that a running server has just received looks unused.
Prune holds the exclusive lock of a store directory, so it waits for every server on the same directory to stop. An S3 store has no lock.
Prune handles a directory or an S3 store of the layout `modified-oci` or `flat`. The default layout is `registry`, so pass `--layout`.
It refuses the `registry` layout with `store layout "registry" is not supported`.
It refuses a tar store with `--tar is set: prune needs a store it can list and write`. A URL store fails the same way with `--url is set`, with or without `--url-write`. An ssh store fails the same way with `--ssh is set`.
Prune also refuses a store where a reachable manifest names a blob by a non-sha256 digest that the pool lacks, a ref directory whose name lies outside the path alphabet of the storage driver, and a `refset.json` that is a directory.
Earlier versions left the first kind of store, and pushing the image again with this version mends it. A refused run reports `nothing changed` and leaves the store as it is.

## Podman wrapper

`oci-distproxy podman` serves the store on a random port of `127.0.0.1` and runs podman with every argument after `--`.

```sh
oci-distproxy podman --dir ./store --layout flat -- run --rm docker.io/library/busybox:1.37.0 true
```

The wrapper writes a `registries.conf` for the run into a temporary directory and points `CONTAINERS_REGISTRIES_CONF` at it.
The file sends every registry host of the store to the local server, and podman keeps the original image name.
The wrapper removes the directory when podman exits. Your podman configuration files stay unchanged.

- Image refs need their full name. A short name such as `busybox` fails.
- The file blocks every other registry with one wildcard entry per top-level domain and per last number of an IPv4 address.
- The block is best-effort. It misses a registry host without a dot, such as `localhost:5000`, and an IPv6 address.
- podman matches a wildcard entry at the first place its suffix appears in the host. The block therefore also misses a host where a label between the first and the last starts with the last label, such as `registry.company.com` or `192.168.1.1`.
- `--read-only` rejects every write. `serve.read_only` and `serve.write_once` apply as well.
- The wrapper needs a local podman. A remote podman client hands the work to a podman service, and that service never reads the generated file.
- The wrapper therefore asks `podman info` before each run and refuses a remote client, such as podman with `CONTAINER_HOST` or `--remote`.
- `--podman-bin` names the podman executable. The default is `podman` from `PATH`.
- The exit code is the exit code of podman. A failure of the wrapper itself exits with 125.

`oci-distproxy podman pull` takes the image refs as arguments and the podman pull options after `--`.
It serves the store read-only.

```sh
oci-distproxy podman pull --dir ./store --layout flat docker.io/library/ubuntu:24.04 -- --platform linux/arm64
```

- Each ref needs its full name with a registry host. `ubuntu` and `library/ubuntu` fail before podman runs.
- `--all` pulls every tag of the store and takes no ref. It needs the layout `flat` or `modified-oci`.
- podman cannot list tags behind the generated file. The wrapper expands `--all-tags` and `-a` after `--` to every tag of each given repository in the store.
- A ref names a registry host with a port as it is, such as `registry.corp:5000/team/app:v1`. The wrapper translates it to the alias `registry.corp_5000` of the store, and podman keeps the real name.
- The wrapper refuses a registry host given as an IPv6 address.

`--verify` makes podman check the GPG signatures that `oci-distproxy gpg sign` stored. See [GPG sign and verify](#gpg-sign-and-verify).

```sh
oci-distproxy podman pull --verify --key-file ./trusted.gpg --dir ./store docker.io/library/busybox:1.37.0
```

- podman checks the signatures. The wrapper checks no signature itself. The wrapper checks that the key file is a readable regular file. The wrapper refuses fingerprints and `--signature-policy` as described below.
- podman trusts every key of the key file. `--key-file` or `gpg.verify.key_file` names the file. The file holds binary or armored public keys.
- A podman policy cannot pin fingerprints. The wrapper refuses `--verify` when `--fingerprint`, `gpg.verify.fingerprints` or `OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS` names fingerprints. Give a key file that holds only the trusted keys.
- The wrapper refuses `--verify` without a key file. The wrapper also refuses a `--signature-policy` option after `--`.
- The wrapper writes a policy into the temporary directory of the run. The wrapper passes the policy to every podman pull of the run by `--signature-policy` and by `CONTAINERS_POLICY_JSON`. The policy replaces your policy for the run. Your policy file stays unchanged.
- The policy rejects every unsigned image of every registry.
- podman checks the manifest it pulls for its platform. podman never checks the signature of an index.
- The signature must name the ref you asked for. A pull by digest accepts a signature of any tag of the same repository.
- An unsigned image fails the pull. A signature of another key fails the pull. A signature for another ref fails the pull. The exit code is the exit code of podman.
- podman reports an unsigned image as `Source image rejected: A signature was required, but no signature exists`. podman reports a signature of another key as `Source image rejected: Key not found for key ID … in signature`. podman reports a signature for another ref as `Source image rejected: Signature for identity "…" is not accepted`.
- `--verify` works with `--all` and with `--all-tags`. Each pulled tag needs its own signature.
- `podman.verify: true` in the config file turns `--verify` on for every `oci-distproxy podman pull`. `OCI_DISTPROXY_PODMAN_VERIFY=true` does the same. `--verify=false` turns it off for one pull.
- The pass-through form `oci-distproxy podman -- pull …` ignores `podman.verify` and checks no signature. The wrapper prints a warning line to standard error for it.
- The server of a `--verify` run announces the registry signatures extension. podman reads the signatures through it. `serve`, `skopeo copy`, `podman push`, `oci-distproxy podman -- …` and every `oci-distproxy oras` command never announce it.

`oci-distproxy podman push` pushes one local image into the store and takes the podman push options after `--`.

```sh
oci-distproxy podman push --dir ./store docker.io/example/app:v1
```

- The destination is always the store, under the original name of the image. The push never reaches a real registry.
- A registry host with a port goes into the store under its alias: `registry.corp:5000/team/app:v1` lands at `registry.corp_5000/team/app:v1`.
- The wrapper adds `--compression-format zstd:chunked --compression-level 20` when neither option follows `--`. Either option turns both defaults off.
- Recompression changes the layer digests and the manifest digest. Under write-once, a second push of the same tag with other compression fails.
- `serve.read_only`, a tar store and a url store without `--url-write` refuse a push.
- The wrapper adds `--remove-signatures` to every push. The default applies to every image. An image that `--verify` checked gets it too.
- podman keeps the signatures of an image that it pulled with a signature check. podman refuses a push that recompresses a compressed layer of such an image. The new layer digests would invalidate the signatures. The store keeps its own signatures as referrers.
- A `--remove-signatures` or `--remove-signatures=<bool>` option after `--` turns the default off.

### Staged store

`oci-distproxy podman push` and `oci-distproxy podman pull` use the staged store when no store flag, no store key of the config file and no store variable of the environment names a store.

```sh
oci-distproxy podman push docker.io/example/app:v1
oci-distproxy podman pull docker.io/example/app:v1
```

```yaml
staged:
  dir: /data/oci-distproxy/staged
```

- The `staged.dir` key of the config file or the `OCI_DISTPROXY_STAGED_DIR` environment variable names the directory of the staged store. The variable wins over the key. A relative directory starts at the working directory. No flag names it.
- Without `staged.dir` the staged store is the store directory `oci-distproxy/store` below the user cache directory. On Linux that is `${XDG_CACHE_HOME:-$HOME/.cache}/oci-distproxy/store`.
- A command picks its store in this order: a store location such as `--dir` or `store.dir`, then `staged.dir`, then `oci-distproxy/store` below the user cache directory.
- The staged store has the layout `registry`. A layout other than `registry` without a store location fails. Name a store with `--dir` to use another layout.
- `podman push` creates the staged store when it is missing. `podman pull` never creates it. A push that fails because podman is missing or remote creates nothing.
- An empty store location flag never selects the staged store. It fails instead.
- The staged store stays after a run, so a later push reuses the layers it holds.
- `oci-distproxy store hold` uses the staged store too. `--ssh <host>` without a directory names the staged store of the far node. `scp pull` and `scp push` use the staged store of the far node. The far node locates its staged store by its own `staged.dir`. Every other command still needs a named store.

## Scp

`oci-distproxy scp pull` and `oci-distproxy scp push` copy images between the podman storage of this node and the podman storage of another node over ssh.
No registry needs to be reachable from both nodes. The images travel through the staged store of the far node. See [SSH stores](#ssh-stores) for the ssh side and the needs of the far node.

```sh
oci-distproxy scp pull build-host docker.io/example/app:v1
oci-distproxy scp push build-host docker.io/example/app:v1 docker.io/example/db:v2 -- --quiet
```

`scp pull <host> <ref>...` runs these steps in order:

1. The far node pushes each ref from its podman storage into its staged store, as `oci-distproxy podman push` does there.
2. This node prints a note when its podman pulls whole layers. See [Partial pull](#partial-pull).
3. This node pulls every ref from the far staged store into its podman storage, as `oci-distproxy podman pull --ssh <host>` does.

`scp push <host> <ref>...` runs these steps in order:

1. This node pushes each ref from its podman storage into the far staged store, as `oci-distproxy podman push --ssh <host>` does.
2. The far node pulls every ref from its staged store into its podman storage, as `oci-distproxy podman pull` does there.

- Each push writes `zstd:chunked` layers, as `oci-distproxy podman push` does.
- Write the host as ssh takes it. A host with a colon fails, because scp always uses the staged store of the far node.
- Each ref needs its full name with a registry host and a tag or a digest, such as `docker.io/example/app:v1`. A ref without tag and digest fails.
- The options after `--` go to the podman of this node. `scp pull` passes them to `podman pull`, and `scp push` passes them to `podman push`. The far podman gets no option.
- The far node uses the staged store of its own `staged.dir`, or the default location without it. It ignores its own store settings, such as `store.dir`. See [Staged store](#staged-store).
- The far staged store keeps the images after the run. This node uses no staged store of its own.
- The far node takes the lock of its staged store in each step and releases it at the end of the step. Another process may change the far staged store between two steps.
- `scp` takes `--ssh-bin`, `--remote-bin` and `--podman-bin`. It takes no store flag.

### Exit codes and interrupts

- Exit code 0 means every ref was copied.
- A podman that fails on either node ends the run. The exit code is the exit code of that podman.
- Exit code 125 means a failure of the wrapper on either node. A missing ssh or podman, a failure of ssh, a far node without oci-distproxy or with one too old for scp, a host with a colon and a ref without tag and digest are failures of the wrapper.
- An interrupt during a step of the far node exits with 125.
- An interrupt during the podman of this node exits with the exit code of that podman, such as 130 after Ctrl-C.

Ctrl-C reaches the podman of this node and every ssh command of the run. sshd sends no signal to the far oci-distproxy.
The far oci-distproxy sees the end of its connection, stops its podman with SIGTERM and releases the lock of its staged store. Run the command again after an interrupt.

### Partial pull

A partial pull fetches only the parts of a `zstd:chunked` layer that the pulling node lacks.
The pulling node needs the storage driver `overlay` and `enable_partial_images = "true"` in the `pull_options` of its `storage.conf`. Otherwise podman pulls whole layers.
This node pulls in `scp pull`. The far node pulls in `scp push`.

```toml
[storage]
driver = "overlay"

[storage.options]
pull_options = {enable_partial_images = "true"}
```

`scp pull` prints one note when the storage driver of the podman of this node is not `overlay`:

```text
note: podman of this node uses the storage driver "vfs" and pulls whole layers: a partial pull needs the driver overlay and enable_partial_images = "true" in the pull_options of storage.conf
```

`podman info` does not show `enable_partial_images`. An overlay node with partial pull turned off therefore gets no note. `scp push` prints no note. scp never edits `storage.conf`.

### Connections and passwords

Each command opens several ssh connections. An ssh store opens two. `scp pull` opens three. `scp push` opens two per ref and one more.
ssh asks for a password or a passphrase on the terminal, because the wrapper leaves the terminal to ssh. Each connection asks again.
A key agent or a shared connection in `~/.ssh/config` avoids the repeated prompts:

```sshconfig
Host build-host
  ControlMaster auto
  ControlPath ~/.ssh/cm-%C
  ControlPersist 60s
```

### Limits

- `podman.verify` of a node applies to the pull on that node. That pull is the pull of this node in `scp pull` and the pull of the far node in `scp push`. scp copies no signature, so the far staged store holds none. A node with `podman.verify` turned on therefore fails the pull.
- `scp pull` checks `podman.verify` of this node only after the far node pushed the refs.
- The wrapper does not recognise every pair of names for one store. See [Store directory lock](#store-directory-lock).

## Skopeo copy

`oci-distproxy skopeo copy` copies images from or to a store.
The command needs no staged oci directory and no containers-storage.
Each side is a store or a real remote registry.
The wrapper serves each store side on a random port of `127.0.0.1`.
The wrapper runs skopeo copy once per image ref.

```sh
oci-distproxy skopeo copy --src-dir ./durable --dest-dir ./export --dest-layout flat docker.io/library/busybox:1.37.0
```

The `--src-*` flags describe the source store.
The `--dest-*` flags describe the destination store.
These flags mirror every store flag. `--src-dir`, `--src-layout`, `--dest-s3-bucket` and `--dest-url-write` are examples.
`--src-remote` marks the source as a real remote registry.
`--dest-remote` marks the destination as a real remote registry.

- The wrapper serves the source store read-only.
- The wrapper serves the destination store writable.
- `serve.write_once` applies to the destination.
- A remote side takes no store flag. skopeo reaches it by the ref. skopeo uses its own credentials and TLS settings for it.
- The wrapper refuses two remote sides. The wrapper refuses a side that is neither a store nor remote. The wrapper refuses the same store on both sides.
- The wrapper refuses a destination that takes no writes. A tar store takes no writes. A url store without `--dest-url-write` takes no writes. `serve.read_only` makes the destination take no writes.
- The command ignores the top-level `store` section. The command defines no bare store flag. `--dir` is a bare store flag.
- `--skopeo-bin` names the skopeo executable. The default is `skopeo` from `PATH`.

Refs come as arguments and from `--refs-file`. The file holds one ref per line.
`--refs-file -` reads standard input. The wrapper skips blank lines. The wrapper skips lines that start with `#`.

```sh
oci-distproxy skopeo copy --src-dir ./durable --dest-dir ./export --dest-layout flat --refs-file refs.txt
```

- Each ref needs its full name with a registry host. `busybox` and `library/busybox` fail before anything starts.
- A ref takes a tag or a digest. A ref without a tag and a digest copies `:latest`.
- A registry host with a port uses its alias on a store side. The podman wrapper uses the same alias. `registry.corp:5000/team/app:v1` lives at `registry.corp_5000/team/app:v1` in a store.

`--all` copies every tag of the source store. `--all` takes no ref.
`--all` needs a source store of the layout `flat` or `modified-oci`. A remote source refuses it. A `registry` source refuses it.
The wrapper skips a repository whose name starts with no registry host. The wrapper prints a warning for each skipped repository.

```sh
oci-distproxy skopeo copy --src-dir ./export --src-layout flat --dest-dir ./mirror --dest-layout modified-oci --all
```

Each image runs `skopeo copy --all --preserve-digests`.
The copy keeps every platform and every digest. skopeo never recompresses a layer under these options.
A store side speaks plain HTTP. The wrapper adds `--src-tls-verify=false` for a source store. The wrapper adds `--dest-tls-verify=false` for a destination store.

When the source is a store, the referrers of each image travel with it.
The wrapper asks the source server for the referrers of the image.
The wrapper asks for the referrers of every manifest reachable from the image. The walk includes nested indexes.
The wrapper also asks for the referrers of every referrer.
The wrapper copies each referrer by digest with `skopeo copy --all --preserve-digests`.
A referrer lands in the same repository of the destination. A destination store lists it through its referrers API.
A failed referrer copy fails its image.

Every argument after `--` goes to every skopeo copy run. The referrer copies get the same arguments.
Credentials for a remote side reach every run.

```sh
oci-distproxy skopeo copy --src-remote --dest-dir ./durable --refs-file refs.txt -- --src-creds user:pass
oci-distproxy skopeo copy --src-dir ./durable --dest-remote registry.corp:5000/team/app:v1
```

A `--src-tls-verify` option after `--` replaces the TLS option of the wrapper for the source.
A `--dest-tls-verify` option after `--` replaces the TLS option of the wrapper for the destination.

The wrapper prints `copy <i>/<n> <ref>` before each image. The wrapper continues after a failed ref.
At the end the wrapper prints one line per failed ref and a count. Each line names the ref and the cause.

```
skopeo copy: failed: docker.io/library/none:1: skopeo exited with 2
skopeo copy: 1 of 2 images copied, 1 failed
```

- Exit code 0 means every ref was copied.
- Exit code 1 means at least one ref failed.
- Exit code 125 means a failure of the wrapper. A refused command is a failure of the wrapper. A skopeo executable that the wrapper does not find is a failure of the wrapper.
- An interrupted copy exits with 125.
- An interrupted copy can run again. skopeo sends no blob that the destination already holds. Write-once accepts identical manifests.

The config file holds one store section per side:

```yaml
copy:
  src:
    dir: ./durable
  dest:
    dir: ./export
    layout: flat
skopeo:
  bin: skopeo
```

```sh
oci-distproxy --config ./copy.yaml skopeo copy docker.io/library/busybox:1.37.0
```

Limits:

- The wrapper copies no referrer from a remote source. The wrapper prints one warning about it. `oci-distproxy oras cp` copies them. See [Oras](#oras).
- A remote destination without the referrers API receives the referrer manifests. That destination does not list them. skopeo does not maintain the referrers tag that such a registry needs.
- An option that converts a manifest fails on a referrer. `--format` and the compression options convert a manifest. The error of skopeo passes through.
- Every ref needs a registry host.

## GPG sign and verify

`oci-distproxy gpg sign` signs images of a store with a key of your GnuPG keyring.
`oci-distproxy gpg verify` checks images of a store against trusted public keys.
Each signature is a simple signing signature. `podman push --sign-by` creates the same format.
The store holds each signature as a referrer of the signed manifest.

```sh
oci-distproxy gpg sign --dir ./store --key 46EF57E05B2FC6E609FD3344572A8144D142454B docker.io/library/busybox:1.37.0
oci-distproxy gpg verify --dir ./store --key-file ./trusted.asc docker.io/library/busybox:1.37.0
```

The wrapper opens the store in process. The wrapper listens on no port.
`skopeo standalone-sign` creates each signature. `skopeo standalone-verify` checks each signature.
skopeo works on copies of the manifests and the signatures in a private temporary directory.
Both commands need skopeo and GnuPG.

### Signing

- `--key` takes the full fingerprint of the signing key. A short key id fails.
- The private key stays in your keyring. The wrapper never writes to the GnuPG home. `GNUPGHOME` selects another keyring.
- The gpg agent supplies the passphrase. The agent may ask for it on the terminal.
- `--passphrase-file` names a file that holds the passphrase. The wrapper passes the path to skopeo. The wrapper never reads the file.
- For a multi-platform image the wrapper signs the index and every manifest reachable from it. The walk includes nested indexes. A manifest that the image lists twice gets one signature.
- The wrapper skips a manifest that already has a signature of the same key for the same ref. A repeated sign adds nothing.
- The wrapper checks the present signatures of a manifest before it signs. A signal may end skopeo during that check. The manifest then fails. The wrapper does not sign it. A second signature would otherwise duplicate an accepted one.
- A manifest may hold 64 signature artifacts without an accepted signature of the key for the ref. The wrapper adds no 65th artifact to it. The manifest fails.
- The store must take writes. A tar store refuses a sign. A url store without `--url-write` refuses a sign. `serve.read_only` refuses a sign.

The report goes to standard error:

```
signed docker.io/library/busybox:1.37.0: 3 manifests signed, 0 already signed
signed registry.corp:5000/team/app:v1: 3 manifests signed, 0 already signed
gpg sign: 2 of 2 refs signed, 0 failed
```

### Verifying

The flags, the environment and the config file name the trusted keys. The store never supplies a trusted key.

- `--key-file` names a file of trusted public keys. The file holds binary or armored keys.
- `--fingerprint` narrows the keys of `--key-file` to the given fingerprints.
- Verify trusts every key of the key file when no layer of the configuration names fingerprints.
- Without `--key-file`, `--fingerprint` names trusted keys of your GnuPG keyring.
- `--fingerprint` takes full fingerprints. The flag repeats. The flag takes a comma-separated list.
- The wrapper refuses an empty `--fingerprint` value. The wrapper also refuses an empty or comma-only `OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS`. An empty list would erase the fingerprints of the config file. Verify would then trust every key of the key file. Leave the flag out and unset the variable to keep the fingerprints of the config file.
- Every subcommand loads the config. An empty or comma-only `OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS` makes every subcommand fail. `oci-distproxy config` and `oci-distproxy serve` fail with it.
- Verify refuses an empty fingerprint in the config file.
- A verify with neither a key file nor fingerprints fails.

```sh
oci-distproxy gpg verify --dir ./store --fingerprint 21CA89509E2B82A36A377FF10BADA51090B8839C,46EF57E05B2FC6E609FD3344572A8144D142454B registry.corp:5000/team/app:v1
```

A manifest passes when skopeo accepts one of its signatures.
A ref passes when its manifest passes. For a multi-platform image the index and every manifest reachable from it must pass. The walk includes nested indexes.
A missing signature fails the ref. A signature for another ref fails the ref. A signature of an untrusted key fails the ref. A changed manifest fails the ref.
A signature artifact that the store does not serve intact fails its manifest. The wrapper reads at most 1 MiB of a signature.
A check that a signal or an interrupt cuts short fails its manifest. An accepted signature of the same manifest does not change that.
A manifest above 4 MiB fails the ref. A referrers page above 4 MiB fails the ref. An image with more than 256 reachable manifests fails the ref. A manifest with more than 64 signature artifacts fails the ref. Sign applies the same limits.
Verify opens the store read-only. Verify works on a tar store.

The report names each failed manifest and the reason from skopeo:

```
failed docker.io/library/busybox:1.37:
  sha256:90b926ec181b7cc16a32e57c695245efc59fb0f6dedf51fd0b3ec2c2260694a5: verifying signature: Docker reference "docker.io/library/busybox:1.37.0" does not match "docker.io/library/busybox:1.37"
  sha256:237751b92a0f7669f719ea64cc6483e02cbb55f2e3681459177fd18732bec0db: verifying signature: Docker reference "docker.io/library/busybox:1.37.0" does not match "docker.io/library/busybox:1.37"
  sha256:ec75d954844835c68d7c4ee44fe1e861710e394db1b61f6a599745a013bd5a0c: verifying signature: Docker reference "docker.io/library/busybox:1.37.0" does not match "docker.io/library/busybox:1.37"
gpg verify: 0 of 1 refs verified, 1 failed
```

### Identity

A signature names the ref it was made for. skopeo normalises that name. skopeo compares it exactly.

- Each ref needs its full name with a registry host. `busybox` and `library/busybox` fail before anything starts.
- A ref without a tag and a digest names `:latest`. `docker.io/busybox` names `docker.io/library/busybox:latest`.
- A tag ref and a digest ref of one image are different identities. Verify needs the ref that was signed. Sign the digest ref to verify by digest.
- A digest ref signs the index and every manifest reachable from it under that digest ref.
- A signature names the real registry host with its port. The signature of `registry.corp:5000/team/app:v1` names `registry.corp:5000`. The store keeps the image under the alias `registry.corp_5000`. The ref `registry.corp_5000/team/app:v1` fails.

### Signature artifact

Each signature is an OCI image manifest with these parts:

- The artifact type is `application/vnd.oci-distproxy.simplesigning.v1`.
- The config is the OCI empty descriptor.
- One layer of the media type `application/vnd.oci-distproxy.simplesigning.v1+pgp` holds the signature.
- The subject is the signed manifest.
- The annotations `io.github.ngicks.oci-distproxy.signature.reference` and `io.github.ngicks.oci-distproxy.signature.fingerprint` name the ref and the key. The annotations are informational. Verify never reads them.

`oci-distproxy skopeo copy` copies the referrers of an image from a source store.
Signatures travel with their image. The destination verifies the same way.

```sh
oci-distproxy skopeo copy --src-dir ./store --dest-dir ./export --dest-layout flat docker.io/library/busybox:1.37.0
oci-distproxy gpg verify --dir ./export --layout flat --key-file ./trusted.asc docker.io/library/busybox:1.37.0
```

### Exit codes and configuration

- Exit code 0 means every ref passed.
- Exit code 1 means at least one ref failed.
- Exit code 125 means a failure of the wrapper. A refused command is a failure of the wrapper. A skopeo executable that the wrapper does not find is a failure of the wrapper.
- An interrupted run exits with 125.

Both commands read the top-level `store` section. Both commands take the store flags. `--dir`, `--layout` and `--s3-bucket` are store flags.
`--skopeo-bin` names the skopeo executable.
`sign` reads the `gpg.sign` section. `sign` takes `--key` and `--passphrase-file`.
`verify` reads the `gpg.verify` section. `verify` takes `--key-file` and `--fingerprint`.

```yaml
store:
  dir: ./store
gpg:
  sign:
    key: 21CA89509E2B82A36A377FF10BADA51090B8839C
    passphrase_file: ./pass
  verify:
    key_file: ./release.gpg
    fingerprints:
      - 21CA89509E2B82A36A377FF10BADA51090B8839C
```

```sh
oci-distproxy --config ./gpg.yaml gpg sign registry.corp:5000/team/app:v1
oci-distproxy --config ./gpg.yaml gpg verify registry.corp:5000/team/app:v1
```

Limits:

- podman and skopeo with a `signedBy` policy read simple signing signatures from a lookaside store or from the registry signatures extension. Only the server of an `oci-distproxy podman pull --verify` run serves that extension.
- Plain podman and plain skopeo never read the signatures that the store keeps as referrers. A `signedBy` policy of your own does not change that.
- `oci-distproxy podman pull` without `--verify` checks no signature. `oci-distproxy skopeo copy` checks no signature.

### Checks by podman

`oci-distproxy podman pull --verify` makes podman check these signatures during a pull. See [Podman wrapper](#podman-wrapper).

- podman checks only the manifest of its platform. `gpg verify` checks the index and every manifest of the image.
- podman trusts every key of the key file. `gpg verify` can pin fingerprints.
- podman stores the image only when a signature passes. `gpg verify` checks the store and pulls nothing.

## Oras

`oci-distproxy oras` runs the oras CLI against stores.
You name each image by its real ref.
The wrapper serves each store on a random port of `127.0.0.1`. The server stops when oras exits.
oras receives the ref with the address of the server in place of the registry host.
oras prints that address in its output. `Pushed [registry] 127.0.0.1:41437/registry.corp_5000/team/notes:v1` is an example.
The wrapper leaves the output of oras unchanged.

The wrapper is tested with oras 1.3.5. `--oras-bin` names the oras executable. The default is `oras` from `PATH`.

Options of oras go after `--`. They go to oras unchanged.
The wrapper does not check an option that points oras away from the store, such as `--oci-layout` or `--resolve`.

### Commands on one store

Eight commands work on one store:

| Command | Store |
| --- | --- |
| `oci-distproxy oras discover` | read-only |
| `oci-distproxy oras resolve` | read-only |
| `oci-distproxy oras pull` | read-only |
| `oci-distproxy oras manifest fetch` | read-only |
| `oci-distproxy oras attach` | writable |
| `oci-distproxy oras push` | writable |
| `oci-distproxy oras tag` | writable |
| `oci-distproxy oras manifest push` | writable |

```sh
echo notes > notes.txt
echo '{"spdxVersion":"SPDX-2.3"}' > sbom.json
oci-distproxy oras push --dir ./store registry.corp:5000/team/notes:v1,v2 notes.txt
oci-distproxy oras attach --dir ./store registry.corp:5000/team/notes:v1 sbom.json -- --artifact-type application/spdx+json
oci-distproxy oras discover --dir ./store registry.corp:5000/team/notes:v1
oci-distproxy oras tag --dir ./store registry.corp:5000/team/notes:v1 v3
oci-distproxy oras resolve --dir ./store registry.corp:5000/team/notes:v3
oci-distproxy oras manifest fetch --dir ./store registry.corp:5000/team/notes:v1 -- --output manifest.json
oci-distproxy oras manifest push --dir ./store registry.corp:5000/team/notes:v4 manifest.json
oci-distproxy oras pull --dir ./store registry.corp:5000/team/notes:v4 -- --output ./out
```

- Each command takes the store flags before the ref. `--dir`, `--layout` and `--s3-bucket` are store flags. Each command reads the top-level `store` section.
- The arguments before `--` are the ref and the operands of the command. The operands are the files of `attach`, `push` and `manifest push` and the new tags of `tag`.
- The ref needs its full name with a registry host. A registry host with a port uses its alias in the store. The podman wrapper uses the same alias.
- `push` and `manifest push` take more tags after the first tag. A comma separates the tags.
- `--config` before the ref is the global flag of oci-distproxy. The `--config` of `oras pull`, `oras attach` and `oras push` goes after `--`.
- oras runs in the current directory. The operands pass unchanged. An operand may start with `-`. `oci-distproxy oras push --dir ./store registry.corp:5000/team/notes:v5 -notes.txt` pushes `-notes.txt`.
- oras refuses an absolute file path on `push` and `attach`. `--disable-path-validation` after `--` lifts that check.
- The wrapper adds `--plain-http`. `discover`, `attach` and `manifest push` also get `--distribution-spec v1.1-referrers-api`. oras then uses the referrers API of the store.
- The wrapper puts its options after the options after `--`. oras takes the last value of a repeated option. The options of the wrapper win over a contrary option such as `--plain-http=false`.
- The wrapper serves the store read-only for `discover`, `resolve`, `pull` and `manifest fetch`.
- A store that takes no writes refuses `attach`, `push`, `tag` and `manifest push` before oras starts. A tar store takes no writes. A url store without `--url-write` takes no writes. `serve.read_only` makes the store take no writes.

```
error: oras tag: tar store "./export.tar" is read-only: oras tag needs a store that takes writes
```

### Copy with referrers

`oci-distproxy oras cp` copies images and their referrers from or to a store.
The command takes the side flags of `oci-distproxy skopeo copy`. `--src-*`, `--dest-*`, `--src-remote` and `--dest-remote` describe the sides.
Refs come as arguments and from `--refs-file`, as in `oci-distproxy skopeo copy`.
The command reads the `copy` section.

```sh
oci-distproxy oras cp --src-dir ./store --dest-dir ./export --dest-layout flat registry.corp:5000/team/notes:v1
```

- Each ref needs its full name with a registry host and a tag or a digest. The wrapper refuses a ref without a tag and a digest.
- The ref names the image on both sides. The wrapper adds `library/` as podman does. `docker.io/busybox:1.37.0` names `docker.io/library/busybox:1.37.0` on a remote side too.
- A ref with a tag and a digest reads the source by digest and writes the destination under the tag.
- Each image runs `oras cp -r`. oras copies the referrers of the image, of its platform manifests and of its referrers.
- Signatures of `oci-distproxy gpg sign` are referrers. They travel with the image. `oci-distproxy gpg verify` passes on the destination.
- The wrapper adds `-r`. The wrapper adds `--from-plain-http` and `--from-distribution-spec v1.1-referrers-api` for a source store. The wrapper adds `--to-plain-http` and `--to-distribution-spec v1.1-referrers-api` for a destination store.
- The wrapper puts its options after the options after `--`. The options of the wrapper win over a contrary option such as `--recursive=false`.
- Every argument after `--` goes to every oras cp run unchanged. oras reaches a remote side with its own credentials and TLS settings. `--from-username` and `--from-plain-http` are options of a remote side.

`oci-distproxy skopeo copy` copies no referrer from a remote source. `oci-distproxy oras cp` copies them.
A second oci-distproxy server plays a remote registry in this example:

```sh
oci-distproxy serve --dir ./export --layout flat --read-only --addr 127.0.0.1:5000
oci-distproxy oras cp --src-remote --dest-dir ./mirror 127.0.0.1:5000/registry.corp_5000/team/notes:v1 -- --from-plain-http
```

The wrapper prints `copy <i>/<n> <ref>` before each image. At the end the wrapper prints one line per failed ref and a count:

```
oras cp: failed: registry.corp:5000/team/none:v1: oras exited with 1
oras cp: 1 of 2 images copied, 1 failed
```

### Exit codes and limits

Exit codes:

- The single-store commands exit with the exit code of oras. A single-store command exits with 128 plus the signal number when a signal ended oras.
- `oras cp` exits with 0 when every ref was copied and with 1 when a ref failed.
- Exit code 125 means a failure of the wrapper. A missing ref, a ref that does not parse, a write to a store that takes no writes, a store that does not open and an oras executable that the wrapper does not find are failures of the wrapper.
- An interrupted `oras cp` exits with 125.

Limits:

- `--platform` of `oras cp` copies one platform manifest. The referrers of the index stay behind. A signature of the index does not travel then.
- `oci-distproxy oras` offers no `blob`, `repo`, `login`, `logout`, `backup`, `restore`, `manifest delete`, `manifest fetch-config` and `manifest index` commands.

## Configuration

Each layer overrides the one before it:

1. Built-in defaults: `layout` is `registry`, `addr` is `127.0.0.1:5000`, and `write_once` is `true`.
2. The config file.
3. Environment variables.
4. Flags set explicitly on the command line.

The `--config` flag names the config file. Without it, the `OCI_DISTPROXY_CONF` environment variable names the file.
Without both, the server reads the first of `config.yaml`, `config.yml` and `config.json` in `oci-distproxy` under the user config directory, such as `~/.config/oci-distproxy/config.yaml` on Linux.
A missing config file is no error. A key without a value keeps the value of the lower layer.
A string variable set to the empty string counts as unset. An empty boolean variable and an empty list variable fail.
A store location flag with an empty value fails, such as `--dir ""` from an unset shell variable in `--dir "$STORE"`. This applies to `--dir`, `--tar`, `--url`, `--s3-bucket` and `--ssh` and to their `--src-` and `--dest-` forms. The wrappers and `store hold` exit with 125 for it.
An unknown key produces a warning such as `warning: oci-distproxy: unknown config key: ./config.yaml: serve.colour`.

```yaml
store:
  layout: flat
  s3:
    bucket: images
    prefix: stores/a
    endpoint: http://127.0.0.1:7070
    path_style: true
serve:
  addr: 127.0.0.1:6000
```

| Key | Environment variable | Flag |
| --- | --- | --- |
| `store.dir` | `OCI_DISTPROXY_STORE_DIR` | `--dir` |
| `store.tar` | `OCI_DISTPROXY_STORE_TAR` | `--tar` |
| `store.url` | `OCI_DISTPROXY_STORE_URL` | `--url` |
| `store.url_write` | `OCI_DISTPROXY_STORE_URL_WRITE` | `--url-write` |
| `store.stage_dir` | `OCI_DISTPROXY_STORE_STAGE_DIR` | `--stage-dir` |
| `store.s3.bucket` | `OCI_DISTPROXY_STORE_S3_BUCKET` | `--s3-bucket` |
| `store.s3.prefix` | `OCI_DISTPROXY_STORE_S3_PREFIX` | `--s3-prefix` |
| `store.s3.region` | `OCI_DISTPROXY_STORE_S3_REGION` | `--s3-region` |
| `store.s3.endpoint` | `OCI_DISTPROXY_STORE_S3_ENDPOINT` | `--s3-endpoint` |
| `store.s3.path_style` | `OCI_DISTPROXY_STORE_S3_PATH_STYLE` | `--s3-path-style` |
| `store.ssh` | `OCI_DISTPROXY_STORE_SSH` | `--ssh` |
| `store.layout` | `OCI_DISTPROXY_STORE_LAYOUT` | `--layout` |
| `staged.dir` | `OCI_DISTPROXY_STAGED_DIR` | none |
| `serve.addr` | `OCI_DISTPROXY_SERVE_ADDR` | `--addr` |
| `serve.read_only` | `OCI_DISTPROXY_SERVE_READ_ONLY` | `--read-only` |
| `serve.write_once` | `OCI_DISTPROXY_SERVE_WRITE_ONCE` | `--write-once` |
| `podman.bin` | `OCI_DISTPROXY_PODMAN_BIN` | `--podman-bin` |
| `podman.verify` | `OCI_DISTPROXY_PODMAN_VERIFY` | `--verify` of `podman pull` |
| `copy.src.<store key>` | `OCI_DISTPROXY_COPY_SRC_<store variable>` | `--src-<store flag>` |
| `copy.dest.<store key>` | `OCI_DISTPROXY_COPY_DEST_<store variable>` | `--dest-<store flag>` |
| `copy.src_remote` | `OCI_DISTPROXY_COPY_SRC_REMOTE` | `--src-remote` |
| `copy.dest_remote` | `OCI_DISTPROXY_COPY_DEST_REMOTE` | `--dest-remote` |
| `skopeo.bin` | `OCI_DISTPROXY_SKOPEO_BIN` | `--skopeo-bin` |
| `oras.bin` | `OCI_DISTPROXY_ORAS_BIN` | `--oras-bin` |
| `ssh.bin` | `OCI_DISTPROXY_SSH_BIN` | `--ssh-bin` |
| `scp.remote_bin` | `OCI_DISTPROXY_SCP_REMOTE_BIN` | `--remote-bin` |
| `gpg.sign.key` | `OCI_DISTPROXY_GPG_SIGN_KEY` | `--key` |
| `gpg.sign.passphrase_file` | `OCI_DISTPROXY_GPG_SIGN_PASSPHRASE_FILE` | `--passphrase-file` |
| `gpg.verify.key_file` | `OCI_DISTPROXY_GPG_VERIFY_KEY_FILE` | `--key-file` |
| `gpg.verify.fingerprints` | `OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS` | `--fingerprint` |

`serve`, `prune`, `podman`, `gpg` and the single-store `oras` commands share the `store` section. `prune` takes the `--dir`, `--layout` and S3 flags.
`scp pull` and `scp push` read no store setting. They read `ssh.bin`, `scp.remote_bin` and the `podman` section.
The far node of `scp` and of `--ssh <host>` reads `staged.dir` and no store setting.
`OCI_DISTPROXY_GPG_VERIFY_FINGERPRINTS` takes a comma-separated list.
`skopeo copy` and `oras cp` read `copy.src` and `copy.dest` with the keys of the `store` section. For example, `copy.dest.s3.bucket` is `OCI_DISTPROXY_COPY_DEST_S3_BUCKET` and `--dest-s3-bucket`.
The AWS SDK reads its own variables, for example `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `AWS_PROFILE` and `AWS_SHARED_CREDENTIALS_FILE`. oci-distproxy neither reads nor prints them.

`oci-distproxy config` merges the defaults, the file and the environment and prints the result as JSON. `--format` renders a Go template instead.

```sh
$ OCI_DISTPROXY_STORE_S3_REGION=eu-west-1 oci-distproxy --config ./config.yaml config --format '{{.Store.S3.Bucket}} {{.Store.S3.Prefix}} {{.Store.S3.Region}}'
images stores/a eu-west-1
```

## Development

The repository holds two Go modules:

- `oci-distproxy-lib` contains the storage drivers, the layouts, the embedded registry server, the referrers API, write-once and prune.
- `oci-distproxy-cli` contains the `oci-distproxy` binary and its configuration.

The cli module resolves the lib module through `go.work` until the lib module is published. `go.work` is not committed. Run `just work` to create it. `go generate` needs it as well.
Until the lib module is published, `go mod tidy` fails in the cli module, and so does `just tidy`.

| Recipe | Action |
| --- | --- |
| `just work` | Create or update `go.work`. |
| `just build` | `go build ./...` in both modules |
| `just test` | `go test -short ./...` in both modules. It skips the 5 GiB stream test and the S3 tests. |
| `just test-full` | `go test ./...` in both modules. The stream test needs about 8 GiB free under `TMPDIR`. |
| `just fmt`, `just lint`, `just vet` | `golangci-lint fmt`, `golangci-lint run`, `go vet` with the `ngcheckers` analyzers |
| `just generate` | `go generate ./...` in the cli module |
| `just check` | `fmt`, `lint`, `vet` and `test` |

The S3 tests run `versitygw` as the S3 service with `go run github.com/versity/versitygw/cmd/versitygw@v1.11.0`.
When `go run` fails, they use a `versitygw` binary on `PATH`. The first run needs network access and takes about a minute.
The S3 driver suite of the reference registry writes the 5 GiB stream outside short mode as well.
Do not run the full S3 driver suite with the race detector on a small machine. The race detector multiplies the memory the suite and `versitygw` need.

The OCI distribution-spec conformance suite runs with the `conformance` build tag.
It runs every category on `dir` with `registry`, `modified-oci` and `flat`, on `s3` with the same three, and on `http-write` with `flat`.
The subtests are named `TestConformance/<kind>/<layout>/<category>`. `TestConformance/s3/flat/push` is one of them.
The `s3` rows skip in short mode and when `versitygw` cannot start. The test downloads and builds the suite on first use and caches the binary under the user cache directory.

```sh
cd oci-distproxy-lib
go test -tags conformance -count=1 -v ./internal/conformance/
```

The kama generator writes the partial config models and the field tree in the help text of `oci-distproxy config`.
Regenerate them after changing `Config` with `just generate`, or with `go generate ./distproxy` inside `oci-distproxy-cli`. Never edit the `*.kama_partial.go` files by hand.

## License

MIT License. See [LICENSE](LICENSE).
