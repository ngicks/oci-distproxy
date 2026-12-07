# skopeo output for an OCI layout with a shared blob directory

These files show what skopeo writes for one OCI image layout directory whose blobs live in a shared directory.
The modified-oci layout stores each ref in the same shape.

Recorded with `skopeo version 1.25.2` on linux/amd64:

```sh
skopeo copy --dest-shared-blob-dir "$W/blobs" \
  docker://docker.io/library/busybox@sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4 \
  "oci:$W/dir:1.38.0"
```

The digest pins the image index that `busybox:1.38.0` named at the time of recording.

- `oci-layout` and `index.json` are copies of `$W/dir/oci-layout` and `$W/dir/index.json`.
- `listing.txt` is the output of `find . | sort` in `$W`, without the leading `./`.
- The layer blobs are not committed. skopeo resolved the multi-platform image to its linux/amd64 manifest.
- `$W/dir/blobs` stays empty. Every blob lands in `$W/blobs/sha256/<hex>`.
