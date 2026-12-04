# skopeo output for an OCI layout with a shared blob directory

These files show what skopeo writes for one OCI image layout directory whose blobs live in a shared directory.
The modified-oci layout stores each ref in the same shape.

Recorded with `skopeo version 1.25.2` on linux/amd64:

```sh
skopeo copy --dest-shared-blob-dir "$W/blobs" \
  docker://docker.io/library/busybox:latest "oci:$W/dir:latest"
```

- `oci-layout` and `index.json` are copies of `$W/dir/oci-layout` and `$W/dir/index.json`.
- `listing.txt` is the output of `find . | sort` in `$W`, without the leading `./`.
- The layer blobs are not committed. skopeo resolved the multi-platform image to its linux/amd64 manifest.
- `$W/dir/blobs` stays empty. Every blob lands in `$W/blobs/sha256/<hex>`.
