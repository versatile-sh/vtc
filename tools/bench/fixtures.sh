#!/usr/bin/env bash
# Builds the benchmark fixtures under $1: echo and cobra at pinned commits, and a generated Go module with sleeping tests.
set -euo pipefail
D=$1
mkdir -p "$D"

pin() {
  local name=$1 repo=$2 sha=$3
  mkdir -p "$D/$name"
  git -C "$D/$name" init -q
  git -C "$D/$name" fetch -q --depth 1 "https://github.com/$repo.git" "$sha"
  git -C "$D/$name" checkout -q FETCH_HEAD
  printf '.shinsoku\n' >> "$D/$name/.git/info/exclude"
}

pin echo labstack/echo 59aacddc4a13904b8a80a76f1ec838c495b5feca
pin cobra spf13/cobra adbc8813901bba65827259daa8e22ff94ec1f30e

S=$D/synth
mkdir -p "$S"
cd "$S"
git init -q
printf 'module synth\n\ngo 1.22\n' > go.mod
printf '.shinsoku\n' > .gitignore
awk 'BEGIN {
  seed = 12345
  for (p = 0; p < 120; p++) {
    dir = sprintf("p%03d", p)
    system("mkdir -p " dir)
    print "package " dir > (dir "/p.go")
    out = dir "/p_test.go"
    print "package " dir "\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n" > out
    for (t = 0; t < 4; t++) {
      seed = (seed * 1103515245 + 12345) % 2147483648
      ms = 10 + (int(seed / 65536) % 90)
      if (int(seed / 7) % 10 == 0) ms += 300
      printf "func TestT%d(t *testing.T) {\n\ttime.Sleep(%d * time.Millisecond)\n}\n\n", t, ms >> out
    }
    close(out)
  }
}'
git add -A
git -c user.email=bench@example.invalid -c user.name=bench commit -qm fixture
