#!/usr/bin/env bash
# Builds vtc from this tree for every release platform and runs the release SBOM tool's check on the binaries: every
# linked module has a permissive licence, they were all built with one Go release, and every linked package that holds
# third-party code is listed in tools/release/copied-code.json.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOFLAGS=-trimpath CGO_ENABLED=0
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    exe=vtc
    [[ $os == windows ]] && exe=vtc.exe
    GOOS=$os GOARCH=$arch go build -o "$work/stage/vtc_0.0.0-check_${os}_$arch/$exe" ./cmd/vtc
  done
done
go run ./tools/release/sbom check -version 0.0.0-check -src . -modcache "$(go env GOMODCACHE)" -stage "$work/stage"
