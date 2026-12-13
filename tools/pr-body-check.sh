#!/usr/bin/env bash
set -euo pipefail

body=${PR_BODY:-}
title=${PR_TITLE:-}
commits=${PR_COMMITS:-0}
changed=${CHANGED_FILES:-}
cla=''
protected_re='^(mise\.toml|\.golangci(-fast)?\.yml|\.revive\.toml|shinsoku\.yml|docs/shinsoku\.schema\.json|tools/bench/fixtures\.sh|LICENSE|\.github/|tools/)'
fail=0

refuse() { echo "::error::$1" >&2; fail=1; }

stripped=$(printf '%s\n' "$body" | sed -E ':a;s/<!--[^>]*-->//g;/<!--/{N;ba}')

section() {
  printf '%s\n' "$stripped" | awk -v h="$1" '
    $0 ~ "^## " { on = ($0 == "## " h); next }
    on { print }'
}

closing=$(printf '%s\n' "$stripped" | grep -ciE '\b(close[sd]?|fix(e[sd])?|resolve[sd]?)[: ]+#[0-9]+' || true)
issue=$(printf '%s\n' "$stripped" | sed -nE 's/^Closes #([0-9]+)[[:space:]]*$/\1/p')
if [ "$closing" != 1 ] || [ "$(printf '%s\n' "$issue" | grep -c .)" != 1 ]; then
  refuse "the body needs exactly one line 'Closes #N' and no other closing keyword (found $closing)"
fi

for name in "Intention" "How this was found" "Proof" "AI use"; do
  text=$(section "$name" | tr -d '[:space:]')
  [ -n "$text" ] || refuse "section '## $name' is missing or empty"
done

no_ai=$(printf '%s\n' "$stripped" | grep -cE '^- \[[xX]\] No AI used' || true)
used_ai=$(printf '%s\n' "$stripped" | grep -cE '^- \[[xX]\] AI used' || true)
[ $((no_ai + used_ai)) = 1 ] || refuse "tick exactly one box in '## AI use'"

if [ -n "$cla" ] && ! printf '%s\n' "$stripped" | grep -qF -- "$cla"; then
  refuse "the body must carry the Contributor Licence Agreement line from CONTRIBUTING.md"
fi

if printf '%s\n' "$title" | grep -qE '^perf(\(|:|!)'; then
  perf=$(section "Performance")
  if [ -z "$(printf '%s' "$perf" | tr -d '[:space:]')" ] || printf '%s\n' "$perf" | grep -qi 'no perf claim'; then
    refuse "a perf title needs the '## Performance' block filled in"
  else
    for key in "Command:" "Machine:" "Count:" "Before:" "After:" "Identity:"; do
      printf '%s\n' "$perf" | grep -qE "^- ${key}[[:space:]]*[^[:space:]]" || refuse "the Performance block needs a filled '- ${key}' line"
    done
  fi
fi

[ "$commits" -le 2 ] || refuse "at most 2 commits per pull request (found $commits)"

if [ -n "${ISSUE_LABELS+x}" ] && ! printf '%s\n' "$ISSUE_LABELS" | grep -qxF 'status: ready'; then
  refuse "issue #${issue:-?} is not marked 'status: ready'; ask a member to accept it first"
fi

protected=$(printf '%s\n' "$changed" | grep -E "$protected_re" || true)
if [ -n "$protected" ]; then
  echo "::warning::protected area touched; the linked issue must name it: $(printf '%s' "$protected" | tr '\n' ' ')"
fi

exit "$fail"
