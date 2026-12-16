#!/usr/bin/env bash
# Fails when a package linked into vtc, its own or a dependency's, imports a network package and
# tools/network-allow.txt does not list it with its reason, or when the list names a package that no longer does.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
allow=tools/network-allow.txt
net='^(net|net/http|net/http/httputil|net/rpc|net/smtp|crypto/tls)$'
found=$(for goos in linux darwin windows; do
  CGO_ENABLED=0 GOOS=$goos GOARCH=amd64 go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{range .Imports}} {{.}}{{end}}{{end}}' ./cmd/vtc
done | awk -v re="$net" '{for (i = 2; i <= NF; i++) if ($i ~ re) {print $1; break}}' | sort -u)
listed=$( { grep -vE '^\s*(#|$)' "$allow" || true; } | awk '{print $1}' | sort -u)
new=$(comm -23 <(echo "$found") <(echo "$listed") | sed '/^$/d')
stale=$(comm -13 <(echo "$found") <(echo "$listed") | sed '/^$/d')
[ -z "$new" ] || { echo "a package linked into vtc imports a network package and $allow does not list it (docs/threat-model.md must say why):" >&2; echo "$new" >&2; exit 1; }
[ -z "$stale" ] || { echo "$allow lists packages vtc no longer links with a network import; remove them:" >&2; echo "$stale" >&2; exit 1; }
echo "no-network: $(echo "$found" | sed '/^$/d' | wc -l) linked packages import a network package, all listed in $allow"
