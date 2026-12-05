# Tasks spanning the Go modules of this repository.

modules := "oci-distproxy-lib oci-distproxy-cli"

default:
    @just --list

# Create or update a local go.work using every module. go.work is not
# committed, so each checkout creates its own.
work:
    test -f go.work || go work init
    go work use {{modules}}

# Tidy every module.
tidy:
    for m in {{modules}}; do (cd $m && go mod tidy); done

# Regenerate generated sources.
generate:
    cd oci-distproxy-cli && go generate ./...

# Download the IANA list of top-level domains that the podman wrapper blocks.
refresh-tlds:
    #!/usr/bin/env bash
    set -euo pipefail
    dest=oci-distproxy-cli/distproxy/podmanconf/tlds-alpha-by-domain.txt
    tmp="$(mktemp "$dest.XXXXXX")"
    trap 'rm -f "$tmp"' EXIT
    curl -fsSL -o "$tmp" https://data.iana.org/TLD/tlds-alpha-by-domain.txt
    if ! head -n 1 "$tmp" | grep -q '^# Version '; then
        echo "refresh-tlds: the download is empty or lacks the '# Version' header" >&2
        exit 1
    fi
    chmod 644 "$tmp"
    mv "$tmp" "$dest"

build:
    for m in {{modules}}; do (cd $m && go build ./...); done

# The storage driver suite of the reference registry writes a 5 GiB stream
# unless -short is set.
test:
    for m in {{modules}}; do (cd $m && go test -short ./...); done

# Run every test, including the 5 GiB stream test. TMPDIR needs about 8 GiB free.
test-full:
    for m in {{modules}}; do (cd $m && go test ./...); done

# Format with the project's golangci-lint formatters.
fmt:
    for m in {{modules}}; do (cd $m && golangci-lint fmt ./...); done

lint:
    for m in {{modules}}; do (cd $m && golangci-lint run ./...); done

vet:
    for m in {{modules}}; do (cd $m && go vet -vettool="$(command -v ngcheckers)" ./...); done

check: fmt lint vet test
