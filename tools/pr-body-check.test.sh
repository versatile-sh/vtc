#!/usr/bin/env bash
set -euo pipefail
check=$(cd "$(dirname "$0")" && pwd)/pr-body-check.sh
cla=''

good='<!-- note -->
Closes #12

## Intention
Stop a double read.

## How this was found
- Where: profile top.

## Proof
- Test: TestX.

## Performance
no perf claim

## AI use
- [x] No AI used
- [ ] AI used: tool, parts
'

perf_block='## Performance
- Command: run the suite
- Machine: 8 core
- Count: 10 both sides
- Before: 120 ms
- After: 90 ms
- Identity: output hash equal
'

expect_ok() {
  if ! env "$@" "$check" >/dev/null 2>&1; then echo "FAIL: expected pass: $*" >&2; exit 1; fi
}
expect_fail() {
  if env "$@" "$check" >/dev/null 2>&1; then echo "FAIL: expected refusal: $*" >&2; exit 1; fi
}

expect_ok "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=2
expect_fail "PR_BODY=${good/Closes #12/}" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=$good
Fixes #13" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=${good/Closes #12/Closes #12
Closes #13}" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=${good/- \[x\] No AI used/- [ ] No AI used}" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=${good/- \[ \] AI used/- [x] AI used}" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=${good/Stop a double read./}" "PR_TITLE=docs: x" PR_COMMITS=1
expect_fail "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=3
expect_fail "PR_BODY=$good" "PR_TITLE=perf(core): faster" PR_COMMITS=1
expect_ok "PR_BODY=${good/no perf claim/$perf_block}" "PR_TITLE=perf(core): faster" PR_COMMITS=1
expect_fail "PR_BODY=${good/no perf claim/${perf_block/Identity: output hash equal/Identity:}}" "PR_TITLE=perf(core): faster" PR_COMMITS=1
expect_ok "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=1 "ISSUE_LABELS=type: perf
status: ready"
expect_fail "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=1 "ISSUE_LABELS=status: needs-decision"
expect_ok "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=1 "CHANGED_FILES=mise.toml"

warns() {
  local out
  out=$(env "PR_BODY=$good" "PR_TITLE=docs: x" PR_COMMITS=1 "CHANGED_FILES=$1" "$check" 2>&1 || true)
  case $out in *'::warning::protected area touched'*) return 0 ;; *) return 1 ;; esac
}
warns ".config/lint/.golangci.yml" || { echo "FAIL: .config/lint/ must be a protected area" >&2; exit 1; }
warns ".config/lint/golangci.local.yml" || { echo "FAIL: .config/lint/ must be a protected area" >&2; exit 1; }
if warns ".golangci.yml"; then echo "FAIL: the old root lint config is not a protected path" >&2; exit 1; fi
if warns "internal/app/x.go"; then echo "FAIL: internal/ is not a protected area" >&2; exit 1; fi
echo ok
