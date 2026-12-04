# oci-distproxy

oci-distproxy serves a prepared image store as a catch-all OCI registry from a single binary.
The binary embeds the reference distribution registry `github.com/distribution/distribution/v3` as a library.
The store uses the registry's own on-disk layout.
Wrapper commands for `podman` and `skopeo` are meant to start the server in-process.
These wrappers are planned. Today the binary provides the standalone `serve` command.

## Status

Available today:

- `oci-distproxy serve` serves a store directory over plain HTTP.
- Catch-all naming puts the registry host into the repository name.
- The referrers API is available.
- The write-once switch is on by default, and the read-only switch is available.
- Configuration comes from a file, environment variables and flags.
- The OCI distribution-spec conformance suite v1.1.1 passes in the pull, push, content-discovery and content-management categories.

Planned and not available yet:

- Export layouts `modified-oci` and `flat`.
- A read-only store backed by a tar archive.
- S3 and HTTP file server backends.
- `podman` and `skopeo` wrapper commands that start the server in-process on a random port.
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

Pull it back into an OCI layout directory:

```sh
skopeo copy --all --preserve-digests --src-tls-verify=false \
  docker://127.0.0.1:5000/docker.io/library/busybox:latest \
  oci:./out:latest
```

`podman pull --tls-verify=false 127.0.0.1:5000/docker.io/library/busybox:latest` and `podman push --tls-verify=false` work against the server as well.

## Catch-all naming

The first component of a repository name is the registry host of the original image.
The image `docker.io/library/ubuntu:24.04` lives at `<addr>/docker.io/library/ubuntu:24.04`.
The image `ghcr.io/example/app:v1` lives at `<addr>/ghcr.io/example/app:v1`.
One server holds images of any number of registries side by side.
The server never contacts an upstream registry. A request for a missing image returns 404.

## Store layout

The store directory follows the layout of the reference registry's filesystem storage driver.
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

### Prune

An interrupted push leaves files in a store that no image uses.
`oci-distproxy prune` finds them in a store directory of the layout `modified-oci` or `flat`.
It lists pool blobs that no ref reaches, upload leftovers under `.uploads` and the temporary files of interrupted writes.

```sh
oci-distproxy prune --dir ./store --layout flat          # reports only, changes nothing
oci-distproxy prune --dir ./store --layout flat --yes    # removes what the report lists
```

Without `--yes` prune only prints the report.
`--yes` is a flag only. No config key or environment variable sets it.
Prune works offline. Stop every server on the store before running it, because a blob that a running server has just received looks unused.
Prune refuses a store of the layout `registry`, a tar store and a URL store.
The default layout is `registry`, so pass `--layout`.

## Write-once and read-only

Write-once is on by default. Turn it off with `--write-once=false`.

- A push of content the repository already holds succeeds. The server rewrites no file.
- A manifest push by tag fails with HTTP 409 and the error code `DENIED` when the tag already points at another digest.
- The check applies per repository. The same tag name in another repository is independent.
- Deletes stay allowed. Deleting a manifest by digest also removes the tags that point at it, and those tags then accept new content.

skopeo 1.25.1 with `--all --preserve-digests` hides the 409 of an index push.
skopeo retries the push with the Docker manifest list type and then reports `Manifest list was edited, but we cannot modify it: "Instructed to preserve digests"`.
Run skopeo with `--debug` to see the `denied: write-once: ...` message of the server.

`--read-only` rejects every write.

- Write requests fail with HTTP 405.
- The server wraps the store directory in a read-only filesystem, so nothing on disk changes.
- A missing store directory is an error. A read-only server creates no directory.

## Referrers API

`GET /v2/<name>/referrers/<digest>` returns an OCI image index of the manifests that name `<digest>` in their `subject` field.
The `artifactType` query parameter filters the list, and the response then carries `OCI-Filters-Applied: artifactType`.

The server maintains the index on its own:

- A successful manifest push whose body has a `subject` field adds an entry.
  The response carries the `OCI-Subject` header, so clients skip the fallback tag schema.
- Deleting such a manifest by digest removes its entry.

The server builds the index only from manifest pushes it receives.
Referrers recorded only under a `sha256-<hex>` fallback tag are not listed.
Manifests written into the store by another registry are not listed either.

## Configuration

Each layer overrides the one before it:

1. Built-in defaults: `layout` is `registry`, `addr` is `127.0.0.1:5000`, and `write_once` is `true`.
2. The config file.
3. Environment variables.
4. Flags set explicitly on the command line.

The config file is the first of these that exists:

1. The `--config` flag.
2. The `OCI_DISTPROXY_CONF` environment variable.
3. `config.yaml`, `config.yml` or `config.json` in `oci-distproxy` under the user config directory, such as `~/.config/oci-distproxy/config.yaml` on Linux.

A missing config file is no error. Unknown keys produce a warning.

`store.dir` names the store directory.
`store.layout` names the layout of the store: `registry`, `modified-oci` or `flat`.
The server refuses to start on a store that holds another layout than `store.layout`.
`store.url` names the base URL of a flat store on a plain HTTP file server.
Any static file server works, for example `python3 -m http.server`.
It needs `--layout flat` and serves the store read-only.
`store.tar` names a tar file whose root is the root of a `modified-oci` or `flat` store.
`tar -C ./store -cf store.tar .` creates one.
It needs `--layout` and serves the store read-only.

```yaml
store:
  dir: /srv/oci-store
  layout: registry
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
| `store.layout` | `OCI_DISTPROXY_STORE_LAYOUT` | `--layout` |
| `serve.addr` | `OCI_DISTPROXY_SERVE_ADDR` | `--addr` |
| `serve.read_only` | `OCI_DISTPROXY_SERVE_READ_ONLY` | `--read-only` |
| `serve.write_once` | `OCI_DISTPROXY_SERVE_WRITE_ONCE` | `--write-once` |

`oci-distproxy config` merges the defaults, the file and the environment and prints the result as JSON.
`--format` renders a Go template instead.

```sh
OCI_DISTPROXY_SERVE_ADDR=127.0.0.1:7000 oci-distproxy config --format '{{.Serve.Addr}}'
```

## Development

The repository holds two Go modules:

- `oci-distproxy-lib` contains the storage driver, the embedded registry server, the referrers API, write-once and the layout code.
- `oci-distproxy-cli` contains the `oci-distproxy` binary and its configuration.

The cli module resolves the lib module through `go.work` until the lib module is published.
`go.work` is not committed. Run `just work` to create it.
Until the lib module is published, `go mod tidy` fails in the cli module, and so does `just tidy`.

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

Run the OCI distribution-spec conformance suite with the `conformance` build tag:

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
