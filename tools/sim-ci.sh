#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DEFAULT_IMAGE="ghcr.io/catthehacker/ubuntu@sha256:7154a5197902e106c298da92907693aa61ca21b632dc4f824098782a64df0741"
ARCH="linux/arm64"
IMAGE="$DEFAULT_IMAGE"
EVENT="push"
EVENT_FILE=""
LOST_SHARD=""
DIR=""

usage() {
  cat <<'EOF' >&2
usage: tools/sim-ci.sh <dir> [--pr | --event <file>] [--lost-shard <n>] [--arch <linux/arm64|linux/amd64>] [--image <ref>]
EOF
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --pr)
      EVENT="pull_request"
      EVENT_FILE="$ROOT/testdata/sim/ci/event-pr.json"
      shift
      ;;
    --event)
      [ $# -ge 2 ] || usage
      EVENT="pull_request"
      EVENT_FILE="$2"
      shift 2
      ;;
    --lost-shard)
      [ $# -ge 2 ] || usage
      LOST_SHARD="$2"
      shift 2
      ;;
    --arch)
      [ $# -ge 2 ] || usage
      ARCH="$2"
      shift 2
      ;;
    --image)
      [ $# -ge 2 ] || usage
      IMAGE="$2"
      shift 2
      ;;
    -h|--help)
      usage
      ;;
    -*)
      usage
      ;;
    *)
      [ -z "$DIR" ] || usage
      DIR="$1"
      shift
      ;;
  esac
done

[ -n "$DIR" ] || usage

case "$ARCH" in
  linux/arm64) GOARCH_TARGET="arm64" ;;
  linux/amd64) GOARCH_TARGET="amd64" ;;
  *)
    echo "unsupported --arch: $ARCH (expected linux/arm64 or linux/amd64)" >&2
    exit 2
    ;;
esac

command -v act >/dev/null 2>&1 || { echo "act not found in PATH" >&2; exit 2; }
command -v docker >/dev/null 2>&1 || { echo "docker not found in PATH" >&2; exit 2; }
command -v unzip >/dev/null 2>&1 || { echo "unzip not found in PATH" >&2; exit 2; }

mkdir -p "$DIR"
DIR="$(cd "$DIR" && pwd)"

if [ ! -f "$DIR/vtc.yml" ]; then
  cp -R "$ROOT/examples/go/." "$DIR/"
fi

if [ ! -d "$DIR/.git" ]; then
  git -C "$DIR" init -q -b main
  git -C "$DIR" config user.name "vtc-sim"
  git -C "$DIR" config user.email "sim@example.com"
  git -C "$DIR" add .
  git -C "$DIR" commit -q -m "initial example"
fi

if [ "$EVENT" = "pull_request" ] && [ "$(git -C "$DIR" branch --show-current)" = "main" ]; then
  git -C "$DIR" checkout -q -b feat/billing-rate
fi

mkdir -p "$DIR/.git/info"
for pat in ".vtc-sim/" ".github/"; do
  grep -qxF "$pat" "$DIR/.git/info/exclude" 2>/dev/null || printf '%s\n' "$pat" >> "$DIR/.git/info/exclude"
done

mkdir -p "$DIR/.vtc-sim/artifacts" "$DIR/.vtc-sim/cache" "$DIR/.vtc-sim/bin" "$DIR/.github/workflows"
cp "$ROOT/testdata/sim/ci/go-matrix.yml" "$DIR/.github/workflows/go-matrix.yml"

CLEAN_PATH="$(printf '%s\n' "$PATH" | tr ':' '\n' | grep -v 'mise/shims' | paste -sd ':' -)"
BUILD_PATH="$CLEAN_PATH"
if ! PATH="$BUILD_PATH" command -v go >/dev/null 2>&1; then
  BUILD_PATH="$PATH"
fi
(
  cd "$ROOT"
  PATH="$BUILD_PATH" GOOS=linux GOARCH="$GOARCH_TARGET" CGO_ENABLED=0 go build -o "$DIR/.vtc-sim/bin/vtc" ./cmd/vtc
)

ACT_ARGS=(
  "$EVENT"
  -W .github/workflows/go-matrix.yml
  --container-architecture "$ARCH"
  -P "ubuntu-latest=$IMAGE"
  --use-new-action-cache
  --artifact-server-path "$DIR/.vtc-sim/artifacts"
  --cache-server-path "$DIR/.vtc-sim/cache"
  --container-options "-v $DIR/.vtc-sim/bin:/vtc-sim-bin:ro"
)
if docker image inspect "$IMAGE" >/dev/null 2>&1; then
  ACT_ARGS+=(--pull=false)
fi

if [ -n "$EVENT_FILE" ]; then
  HEAD_SHA="$(git -C "$DIR" rev-parse HEAD)"
  EVENT_TMP="$DIR/.vtc-sim/event.json"
  python3 - "$EVENT_FILE" "$EVENT_TMP" "$HEAD_SHA" <<'PY'
import json, sys
src, dst, sha = sys.argv[1], sys.argv[2], sys.argv[3]
with open(src, "r", encoding="utf-8") as f:
    data = json.load(f)
pr = data.setdefault("pull_request", {})
pr.setdefault("head", {})["sha"] = sha
with open(dst, "w", encoding="utf-8") as f:
    json.dump(data, f, indent=2)
PY
  ACT_ARGS+=(-e "$EVENT_TMP")
fi

if [ -n "$LOST_SHARD" ]; then
  ACT_ARGS+=(--env "SIM_LOST_SHARD=$LOST_SHARD")
fi

set +e
(cd "$DIR" && act "${ACT_ARGS[@]}")
ACT_STATUS=$?
set -e

mkdir -p "$DIR/.vtc/runs" "$DIR/.vtc/shards"
COLLECTED=0
while IFS= read -r -d '' zip; do
  unzip -qo "$zip" -d "$DIR/.vtc/runs"
  COLLECTED=$((COLLECTED + 1))
done < <(find "$DIR/.vtc-sim/artifacts" -type f -name 'run-shard-*.zip' -print0 | sort -z)

while IFS= read -r -d '' zip; do
  name="$(basename "$zip" .zip)"
  mkdir -p "$DIR/.vtc/shards/$name"
  unzip -qo "$zip" -d "$DIR/.vtc/shards/$name"
done < <(find "$DIR/.vtc-sim/artifacts" -type f -name 'shard-*.zip' -print0 | sort -z)

PLAN_ZIP="$(find "$DIR/.vtc-sim/artifacts" -type f -name 'plan.zip' | head -n 1 || true)"
if [ -n "$PLAN_ZIP" ]; then
  unzip -qo "$PLAN_ZIP" -d "$DIR/.vtc"
fi

echo "sim:ci collected $COLLECTED shard run artifact(s) into $DIR/.vtc/runs (act exit=$ACT_STATUS)"

if [ -n "$LOST_SHARD" ]; then
  exit 0
fi
exit "$ACT_STATUS"
