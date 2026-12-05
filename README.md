# oci-distproxy

oci-distproxy serves a prepared image store as a catch-all OCI registry from a single binary.
The binary embeds the reference distribution registry `github.com/distribution/distribution/v3` as a library.
A store is a directory, a tar file, a plain HTTP file server or an S3 bucket, and it holds one of three layouts.
The server never contacts an upstream registry.
Wrapper commands for `podman` and `skopeo` are meant to start the server in-process. These wrappers are planned.

## Status

Available today:

- `oci-distproxy serve` serves a store of the layout `registry`, `modified-oci` or `flat` over plain HTTP.
- The server reads an export store from a tar file or from a plain HTTP file server.
- `--url-write` writes a flat store to a plain HTTP file server.
- `--s3-bucket` serves a store of every layout from an S3-compatible bucket.
- The referrers API, write-once and read-only work on every layout.
- `oci-distproxy prune` cleans up what an interrupted push left in an export store.
- The OCI distribution-spec conformance suite v1.1.1 passes all four categories on all three layouts.

Planned and not available yet:

- `podman` and `skopeo` wrapper commands that start the server in-process on a random port.
- A helper that copies images from one store to another.
- A GPG sign and verify helper.

## Quick start

Build the binary. The two Go modules need a local `go.work`, and `just work` creates it.

```sh
just work
cd oci-distproxy-cli
go build -o ~/.local/bin/oci-distproxy ./cmd/oci-distproxy
```

Serve a store directory. `serve` creates the directory when it is missing.
The address `127.0.0.1:0` picks a random port, and the server prints the chosen address on stderr.

```sh
oci-distproxy serve --dir ./store --addr 127.0.0.1:5000
# listening on 127.0.0.1:5000
```

The server speaks plain HTTP. Push a multi-arch image with skopeo:

```sh
skopeo copy --all --preserve-digests --dest-tls-verify=false \
  docker://docker.io/library/busybox:latest \
  docker://127.0.0.1:5000/docker.io/library/busybox:latest
```

Pull it back into an OCI layout directory, or pull it with podman:

```sh
skopeo copy --all --preserve-digests --src-tls-verify=false \
  docker://127.0.0.1:5000/docker.io/library/busybox:latest \
  oci:./out:latest
podman pull --tls-verify=false 127.0.0.1:5000/docker.io/library/busybox:latest
```

A copy between two running servers takes both `--src-tls-verify=false` and `--dest-tls-verify=false`.

## Catch-all naming

The first component of a repository name is the registry host of the original image.
The image `docker.io/library/ubuntu:24.04` lives at `<addr>/docker.io/library/ubuntu:24.04`.
The image `ghcr.io/example/app:v1` lives at `<addr>/ghcr.io/example/app:v1`.
One server holds images of any number of registries side by side.
A request for a missing image returns 404.

## Stores

Exactly one of these options locates the store:

- `--dir <path>` names a store directory. The server reads and writes it.
- `--tar <file>` names a tar file that holds an export store. The server serves it read-only.
- `--url <base>` names the base URL of a flat store on a plain HTTP file server. The server serves it read-only unless `--url-write` is set.
- `--s3-bucket <bucket>` names an S3 bucket. `--s3-prefix` names the key prefix of the store inside it. The server reads and writes it.

`--layout` names the layout of the store. The default is `registry`.

| Layout | Class | Location | Writable | Purpose |
| --- | --- | --- | --- | --- |
| `registry` | durable | `--dir`, `--s3-bucket` | yes | Long-lived store. The stock reference registry reads it too. |
| `modified-oci` | export | `--dir`, `--tar`, `--s3-bucket` | `--dir`, `--s3-bucket` | One OCI image layout directory per ref beside a shared blob directory. |
| `flat` | export | `--dir`, `--tar`, `--url`, `--s3-bucket` | `--dir`, `--s3-bucket`, `--url` with `--url-write` | One directory with one index file. A plain HTTP file server can host it. |

The server detects the layout a store holds and refuses to start when it differs from `--layout`.
The error reads `store directory "./flat" holds the layout "flat" and the configured layout is "modified-oci": set --layout flat`.

### registry

The store follows the layout of the reference registry's filesystem storage driver.
oci-distproxy adds one directory per repository, `_referrers`, for the referrers index.

```text
<store>/docker/registry/v2/
├── blobs/sha256/<first 2 hex>/<hex>/data
└── repositories/<name>/
    ├── _layers/sha256/<hex>/link
    ├── _manifests/
    │   ├── revisions/sha256/<hex>/link
    │   └── tags/<tag>/
    │       ├── current/link
    │       └── index/sha256/<hex>/link
    ├── _uploads/
    └── _referrers/<alg>/<subject hex>/<alg>/<referrer hex>/link
```

Each `link` file holds a digest.
The registry catalog skips directories that start with an underscore, so `_referrers` stays out of `/v2/_catalog`.
The unmodified reference registry v3.1.2 reads a store written by oci-distproxy and serves the same digests.
The reference registry has no referrers API and answers `/v2/<name>/referrers/<digest>` with 404.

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

skopeo reads a ref directory directly with its `oci:` transport. No server is needed:

```sh
skopeo copy --src-shared-blob-dir ./store/blobs \
  oci:./store/refs/docker.io/library/busybox/_tag/latest \
  dir:./out
```

A `_sha256/<hex>` directory works the same way. `--all --preserve-digests` with an `oci:` destination copies the whole index.

### flat

The flat layout keeps every file in one directory and every ref in the file `refset.json`.

```text
<store>/
├── refset.json
├── <alg>_<hex>
└── .uploads/
```

Each blob lives in a file named `<alg>_<hex>`, for example `sha256_<hex>`. Manifests, indexes, configs and layers are all blobs.
`refset.json` has two top-level keys:

- `refs` maps a ref to the folded content of an OCI image layout directory. The keys `oci-layout` and `index.json` hold the content of the two files of a `modified-oci` ref directory.
- `referrers` maps a repository name and a subject digest to the referrer digests. The key is absent while the store holds no referrer.

A ref is `<name>:<tag>` or `<name>@<digest>`.
This `refset.json` comes from a real store and is shortened:

```json
{
  "refs": {
    "docker.io/library/busybox:latest": {
      "oci-layout": { "imageLayoutVersion": "1.0.0" },
      "index.json": {
        "schemaVersion": 2,
        "mediaType": "application/vnd.oci.image.index.v1+json",
        "manifests": [{
          "mediaType": "application/vnd.oci.image.index.v1+json",
          "digest": "sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4",
          "size": 9535,
          "annotations": { "org.opencontainers.image.ref.name": "latest" }
        }]
      }
    },
    "docker.io/library/busybox@sha256:f97baa533a26513c453a362be331a43eb60214302f449c16571b23cea141dce4": {
      "oci-layout": { "imageLayoutVersion": "1.0.0" },
      "index.json": { "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": ["..."] }
    }
  },
  "referrers": {
    "docker.io/library/busybox": {
      "sha256:f97baa533a26513c453a362be331a43eb60214302f449c16571b23cea141dce4": [
        "sha256:2c6c40c60f561aa075b5496c80c32b7101af14d030a5b5f7b7a655c10d2ea580"
      ]
    }
  }
}
```

The server reads `refset.json` once at start and rewrites the whole file on every change of a ref or a referrer.
An unknown top-level key produces a warning, and the server starts.
The warning reads `warning: ocidir: unknown key in refset.json: "futureKey"`.

## Export layouts are not durable forms

`modified-oci` and `flat` are export forms. Use `registry` for a store that must survive interrupted pushes and restarts in every detail.

- Push bookkeeping lives in memory.
- Uploads in progress live under `.uploads`. They do not survive a restart.
- Blob presence comes from the shared pool. Any stored blob counts as present in every repository, also after a restart. A repeated push therefore uploads only the missing blobs. The server stores a blob uploaded by a non-sha256 digest under that digest and under its sha256 digest, and it logs a warning.
- A blob delete through one repository is an in-memory mark. The pool file stays.
- One process writes a store. Two writers overwrite each other's changes.
- The server refuses a ref whose `imageLayoutVersion` it does not know. A flat store then fails at start, and the error names the ref and the version. A `modified-oci` store fails the request that reads the ref.
- The server refuses to start when the directory holds another layout than `--layout` names. See [Stores](#stores).
- An interrupted push leaves blobs that no ref reaches. `oci-distproxy prune` removes them.

## Serving a flat store from a plain HTTP file server

A flat store needs no directory listing, so any static file server can host it.
Without `--url-write`, the server sends only `GET` and `HEAD` requests for known names.
At start it probes the layout markers `/docker/registry/v2`, `/refs`, `/blobs` and `/refset.json` with `HEAD`.
It then reads `refset.json` and the `<alg>_<hex>` blob files.

The file server must meet these requirements:

- It answers `GET` and `HEAD` for existing files with 200.
- It answers a missing name with 404 or 410. Any other status fails the request.
- Range support is optional. oci-distproxy discards the unwanted prefix when a server ignores `Range`.

```sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory ./flat-store
oci-distproxy serve --url http://127.0.0.1:8080/ --layout flat --addr 127.0.0.1:5000
skopeo copy --all --preserve-digests --src-tls-verify=false \
  docker://127.0.0.1:5000/docker.io/library/busybox:latest oci:./out:latest
podman pull --tls-verify=false 127.0.0.1:5000/docker.io/library/busybox:latest
```

The store is read-only. A push fails with HTTP 405, and skopeo reports `StatusCode: 405, "Method not allowed\n"`.

`--url-write` makes the store writable. The server then stores each finished file with one `PUT` and checks its size with `HEAD`.
Uploads in progress stay in a local stage directory until they are complete.
`--stage-dir` names that directory. It must be on a local disk with room for the largest layer.
Without `--stage-dir`, the server creates a new directory below `$TMPDIR` and removes it when it stops.
The server keeps a directory named by `--stage-dir` and removes only the `.uploads` directory inside it at start, because uploads never survive a restart. Run one server per stage directory.

`--url` accepts `http` and `https`. A URL without a host fails with `not a valid url: want http://<host>/<path> or https://<host>/<path>`. User info in the URL is sent as basic authentication. Error messages never show it, and `oci-distproxy config` masks the password and the query.

## Tar stores

`--tar` serves a `modified-oci` or `flat` store from a tar file whose root is the store root.
The store is read-only, and `--layout` is required.

```sh
tar -C ./store -cf store.tar .
oci-distproxy serve --tar store.tar --layout flat --addr 127.0.0.1:5000
```

The archive must contain entries for its directories, as the `tar` command above produces.
An archive without directory entries is not supported at present.

## Write-once and read-only

Write-once is on by default. Turn it off with `--write-once=false`.

- A push of content the repository already holds succeeds. The server rewrites no file.
- A manifest push by tag fails with HTTP 409 and the error code `DENIED` when the tag already points at another digest.
- The check applies per repository. The same tag name in another repository is independent.
- Deletes stay allowed. Deleting a manifest by digest also removes the tags that point at it, and those tags then accept new content.

The error message reads `write-once: tag latest points at sha256:a462..., refusing sha256:6944...` with full digests.

skopeo 1.25 with `--all --preserve-digests` hides the 409 of an index push.
skopeo retries the push with the Docker manifest list type and then reports `Manifest list was edited, but we cannot modify it: "Instructed to preserve digests"`.
Run skopeo with `--debug` to see the `denied: write-once: ...` message of the server.

`--read-only` rejects every write.

- Write requests fail with HTTP 405.
- The server wraps the store directory in a read-only filesystem, so nothing on disk changes.
- A missing store directory is an error. A read-only server creates no directory.

## Referrers API

`GET /v2/<name>/referrers/<digest>` returns an OCI image index of the manifests that name `<digest>` in their `subject` field.
The `artifactType` query parameter filters the list, and the response then carries `OCI-Filters-Applied: artifactType`.
The API works on every layout. Tar and URL stores answer it too.

The server maintains the index on its own:

- A successful manifest push whose body has a `subject` field adds an entry.
  The response carries the `OCI-Subject` header, so clients skip the fallback tag schema.
- Deleting such a manifest by digest removes its entry.

The server builds the index only from manifest pushes it receives.
Referrers recorded only under a `sha256-<hex>` fallback tag are not listed.
Manifests written into a `registry` store by another registry are not listed either.

## Prune

An interrupted push leaves files in an export store that no image uses.
`oci-distproxy prune` lists pool blobs that no ref reaches, upload leftovers under `.uploads` and the temporary files of interrupted writes. It ignores anything under `.uploads` that is not an upload file.
A blob counts as reachable from every ref and every recorded referrer.

```sh
$ oci-distproxy prune --dir ./store --layout flat
floating blob   sha256_9ab68868b560d1a4d1c64643dd6c8c060f69d5a761741d0e10b53512f1ec142c   1000 B (1000 bytes)
floating blob   sha256_ac868d6e222c170292801d3de9fa0474adf5f780d5f6f1fa5cb9def9ded4a947   1000 B (1000 bytes)
would remove 2 files, 2.0 KiB (2000 bytes); run again with --yes to remove them
$ oci-distproxy prune --dir ./store --layout flat --yes
```

The report changes nothing. With `--yes` prune removes the listed files and the empty directories that finished uploads leave under `.uploads`. The summary line then reads `removed 2 files, 2.0 KiB (2000 bytes)`.
A clean store reports `nothing to remove`. `--yes` is a flag only. No config key or environment variable sets it.

Prune works offline. Stop every server on the store before running it, because a blob that a running server has just received looks unused.
Prune handles `--dir` and `--s3-bucket` stores of the layouts `modified-oci` and `flat`. It refuses the `registry` layout, a tar store and a URL store. The default layout is `registry`, so pass `--layout`.
Prune also refuses a store where a reachable manifest names a blob by a non-sha256 digest that the pool lacks, a ref directory whose name lies outside the path alphabet of the storage driver, and a `refset.json` that is a directory. Earlier versions left the first kind of store, and pushing the image again with this version mends it. A refused run reports `nothing changed` and leaves the store as it is.

## Configuration

Each layer overrides the one before it:

1. Built-in defaults: `layout` is `registry`, `addr` is `127.0.0.1:5000`, and `write_once` is `true`.
2. The config file.
3. Environment variables.
4. Flags set explicitly on the command line.

The `--config` flag names the config file. Without it, the `OCI_DISTPROXY_CONF` environment variable names the file.
Without both, the server reads the first of `config.yaml`, `config.yml` and `config.json` in `oci-distproxy` under the user config directory, such as `~/.config/oci-distproxy/config.yaml` on Linux.

A missing config file is no error. Unknown keys produce a warning.
A key without a value keeps the value of the lower layer.

```yaml
store:
  dir: /srv/oci-store
  layout: flat
serve:
  addr: 127.0.0.1:6000
  read_only: false
  write_once: true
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
| `store.layout` | `OCI_DISTPROXY_STORE_LAYOUT` | `--layout` |
| `serve.addr` | `OCI_DISTPROXY_SERVE_ADDR` | `--addr` |
| `serve.read_only` | `OCI_DISTPROXY_SERVE_READ_ONLY` | `--read-only` |
| `serve.write_once` | `OCI_DISTPROXY_SERVE_WRITE_ONCE` | `--write-once` |

`serve` and `prune` share the `store` section.

`--s3-endpoint` names an S3-compatible service. `--s3-path-style` puts the bucket in the URL path. Most S3-compatible services need it.
The S3 credentials come from the default credential chain of the AWS SDK only: `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN`, the shared credentials file selected by `AWS_PROFILE`, or an instance role. No config key, flag or `OCI_DISTPROXY_` variable holds a credential.

`oci-distproxy config` merges the defaults, the file and the environment and prints the result as JSON.
`--format` renders a Go template instead.

```sh
$ OCI_DISTPROXY_SERVE_ADDR=127.0.0.1:7000 oci-distproxy --config ./config.yaml config --format '{{.Store.Layout}} {{.Serve.Addr}}'
warning: oci-distproxy: unknown config key: ./config.yaml: serve.colour
flat 127.0.0.1:7000
```

The `config.yaml` of this example sets `store.layout: flat` and holds the misspelled key `serve.colour`.

## Development

The repository holds two Go modules:

- `oci-distproxy-lib` contains the storage drivers, the layouts, the embedded registry server, the referrers API, write-once and prune.
- `oci-distproxy-cli` contains the `oci-distproxy` binary and its configuration.

The cli module resolves the lib module through `go.work` until the lib module is published.
`go.work` is not committed. Run `just work` to create it.
Until the lib module is published, `go mod tidy` fails in the cli module, and so does `just tidy`.
`go generate` needs `go.work` as well.

The root `justfile` runs each task in both modules:

| Recipe | Action |
| --- | --- |
| `just work` | Create or update `go.work`. |
| `just build` | `go build ./...` |
| `just test` | `go test -short ./...` |
| `just test-full` | `go test ./...` including the 5 GiB stream test |
| `just fmt` | `golangci-lint fmt ./...` |
| `just lint` | `golangci-lint run ./...` |
| `just vet` | `go vet` with the `ngcheckers` analyzers |
| `just generate` | `go generate ./...` in the cli module |
| `just check` | `fmt`, `lint`, `vet` and `test` |

`just test` passes `-short` because the storage driver suite of the reference registry writes a 5 GiB stream otherwise.
`just test-full` runs that test and needs about 8 GiB free under `TMPDIR`.

Run the OCI distribution-spec conformance suite with the `conformance` build tag.
It runs every category on the `registry`, `modified-oci` and `flat` layouts.

```sh
cd oci-distproxy-lib
go test -tags conformance ./internal/conformance/
```

The test downloads and builds the suite on first use and caches the binary under the user cache directory.

The kama generator writes the partial config models and the field tree in the help text of `oci-distproxy config`.
Regenerate them after changing `Config` with `just generate`, or with `go generate ./distproxy` inside `oci-distproxy-cli`.
Never edit the `*.kama_partial.go` files by hand.

## License

MIT License. See [LICENSE](LICENSE).
