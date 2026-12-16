#!/usr/bin/env bash
# Builds the release assets of the pushed tag vX.Y.Z into <out dir>:
#   tools/release-archives.sh X.Y.Z <out dir>
# vtc_<version>_<os>_<arch>.tar.gz (.zip on Windows), each with LICENSE, NOTICE, README.md, CHANGELOG.md, SECURITY.md and
# THIRD_PARTY_NOTICES.txt; the release-wide THIRD_PARTY_NOTICES.txt; the SPDX 2.3 and CycloneDX 1.6 SBOMs; checksums.txt.
# Each binary is built with `go install github.com/versatile-sh/vtc/cmd/vtc@vX.Y.Z`, as users install it, with the Go
# release the tag's go.mod names on its toolchain line.
set -euo pipefail
v=${1:?usage: release-archives.sh X.Y.Z <out dir>}
out=${2:?usage: release-archives.sh X.Y.Z <out dir>}
[[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo "version must be X.Y.Z" >&2; exit 2; }
cd "$(git rev-parse --show-toplevel)"
want=$(git show "v$v:go.mod" | sed -n 's/^toolchain //p')
[[ -n $want ]] || { echo "go.mod at v$v has no toolchain line" >&2; exit 1; }
[[ $(go env GOVERSION) == "$want" ]] || { echo "go is $(go env GOVERSION); v$v is built with $want" >&2; exit 1; }
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"' EXIT
stamp=$(git log -1 --format=%ct "v$v")
export GOENV=off GOWORK=off GOFLAGS=-trimpath CGO_ENABLED=0 GOBIN='' GOTOOLCHAIN=local GOPATH=$work/gopath GOMODCACHE=$work/modcache
host=$(go env GOHOSTOS)_$(go env GOHOSTARCH)
mkdir -p "$work/src" "$work/stage"
git archive "v$v" | tar -x -C "$work/src"
(cd "$work/src" && go build -o "$work/sbom" ./tools/release/sbom)
flags=(-version "$v" -src "$work/src" -modcache "$GOMODCACHE" -stage "$work/stage" -go "$want")
goroot=$(go env GOROOT)
for os in ${RELEASE_OS:-linux darwin windows}; do
  for arch in ${RELEASE_ARCH:-amd64 arm64}; do
    name=vtc_${v}_${os}_${arch}
    exe=vtc
    [[ $os == windows ]] && exe=vtc.exe
    rm -rf "${GOPATH:?}/bin"
    GOOS=$os GOARCH=$arch go install "github.com/versatile-sh/vtc/cmd/vtc@v$v"
    bin=$GOPATH/bin
    [[ ${os}_$arch == "$host" ]] || bin=$GOPATH/bin/${os}_$arch
    mkdir -p "$work/stage/$name"
    install -m 0755 "$bin/$exe" "$work/stage/$name/$exe"
    for f in LICENSE NOTICE README.md CHANGELOG.md SECURITY.md; do git show "v$v:$f" >"$work/stage/$name/$f"; done
  done
done
for dir in "$work"/stage/vtc_"$v"_*; do
  name=$(basename "$dir")
  "$work/sbom" notices "${flags[@]}" -goroot "$goroot" -platform "${name#vtc_"$v"_}" >"$dir/THIRD_PARTY_NOTICES.txt"
  find "$dir" -exec touch -h -d "@$stamp" {} +
  if [[ $name == *_windows_* ]]; then
    (cd "$work/stage" && find "$name" -print | LC_ALL=C sort | TZ=UTC zip -X -D -q -@ "$out/$name.zip")
  else
    tar -C "$work/stage" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$stamp" -cf - "$name" | gzip -n >"$out/$name.tar.gz"
  fi
  echo "built $name"
done
"$work/sbom" notices "${flags[@]}" -goroot "$goroot" >"$out/THIRD_PARTY_NOTICES.txt"
"$work/sbom" documents "${flags[@]}" -dist "$out" -epoch "$stamp"
(cd "$out" && shopt -s nullglob && sha256sum vtc_"${v}"_*.tar.gz vtc_"${v}"_*.zip vtc_"${v}"_sbom.spdx.json vtc_"${v}"_sbom.cdx.json THIRD_PARTY_NOTICES.txt >checksums.txt)
if [[ -x $work/stage/vtc_${v}_$host/vtc ]]; then
  got=$("$work/stage/vtc_${v}_$host/vtc" version 2>&1 | head -1)
  [[ $got == *"v$v"* ]] || { echo "vtc version printed '$got', not v$v" >&2; exit 1; }
  echo "vtc: $got"
fi
