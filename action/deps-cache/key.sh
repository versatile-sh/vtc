#!/usr/bin/env bash
set -euo pipefail

names=(GOVERSION GOOS GOARCH GOAMD64 GOARM64 GOARM GO386 GORISCV64 GOPPC64 CGO_ENABLED GOEXPERIMENT GOFLAGS CC GOMOD GOWORK)
values=()
while IFS= read -r line; do
  values+=("${line%$'\r'}")
done < <(go env "${names[@]}")
[ "${#values[@]}" -eq "${#names[@]}" ] || { echo "key.sh: go env printed ${#values[@]} values for ${#names[@]} names" >&2; exit 1; }

sum() {
  if command -v sha256sum > /dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -c1-64
}

gomod="${values[13]}"
gowork="${values[14]}"
case "$gomod" in
  "" | /dev/null | NUL) echo "key.sh: not in a Go module" >&2; exit 1 ;;
esac
root="${gomod%[/\\]*}"
files=("$root/go.mod" "$root/go.sum" "$root/vendor/modules.txt")
if [ -n "$gowork" ] && [ "$gowork" != off ]; then
  files+=("$gowork" "$gowork.sum")
fi

digest=$(
  for i in $(seq 0 12); do
    printf 'env %s=%s\n' "${names[$i]}" "${values[$i]}"
  done
  printf 'flags %s\n' "${DEPS_FLAGS:-}"
  printf 'packages %s\n' "${DEPS_PACKAGES:-./...}"
  for f in "${files[@]}"; do
    if [ -f "$f" ]; then
      printf 'file %s %s\n' "${f#"$root"}" "$(sum < "$f")"
    else
      printf 'file %s absent\n' "${f#"$root"}"
    fi
  done
)
printf 'vtc-deps-v1-%s-%s-%s-%s\n' "${values[1]}" "${values[2]}" "${values[0]}" "$(printf '%s\n' "$digest" | sum | cut -c1-20)"
