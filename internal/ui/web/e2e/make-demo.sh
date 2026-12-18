#!/bin/sh
set -eu

src=$1
project=$2
vtc=$3

mkdir "$project"
cp -R "$src/." "$project"
cd "$project"
unset DEMO_FLAKE
export VTC_RUN_RECORDS=200

g() {
  git -c user.name=demo -c user.email=demo@example.invalid -c commit.gpgsign=false -c core.hooksPath=/dev/null "$@"
}

run() {
  expected=$1
  status=0
  DEMO_FLAKE=${2:-} "$vtc" run --gate check --all --json > .vtc/demo-report.json || status=$?
  if [ "$status" -ne "$expected" ]; then
    cat .vtc/demo-report.json >&2
    echo "Expected vtc run to exit $expected, got $status" >&2
    exit 1
  fi
}

g init -q -b main
g remote add origin https://github.com/example/shop.git
g add -A
g commit -qm "Add the shop packages"
mkdir .vtc
run 0
run 0
run 0
cat > rates/flaky_test.go <<'G'
package rates

import (
	"os"
	"testing"
	"time"
)

func TestQuoteCache(t *testing.T) {
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(os.Getenv("DEMO_FLAKE")); os.Getenv("DEMO_FLAKE") != "" && err == nil {
		t.Fatal("cache returned a stale quote: got 1.07, want 1.09")
	}
}
G
g add -A; g commit -qm "Cache rate quotes"
run 0
run 1 "$PWD/go.mod"
run 0
cat > billing/timeout_test.go <<'G'
package billing

import (
	"context"
	"testing"
	"time"
)

func TestInvoiceExport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		t.Fatalf("export_test.go:14: %v after 800ms waiting for the invoice writer", ctx.Err())
	}
}
G
g add -A; g commit -qm "Export invoices"
run 1
run 1
git switch -q -c feat/fix-invoice-export
sed 's/2 \* time.Second/100 * time.Millisecond/' billing/timeout_test.go > billing/timeout_test.go.new
mv billing/timeout_test.go.new billing/timeout_test.go
g commit -qam "Stop waiting for the invoice writer"
run 0
run 0
git switch -q main; g merge -q --no-ff feat/fix-invoice-export -m "Merge feat/fix-invoice-export"
run 0
run 0
git switch -q -c feat/split-close
cat > ledger/ledger_test.go <<'G'
package ledger

import (
	"testing"
	"time"
)

func check(t *testing.T, wait time.Duration, entries []int, want int) {
	t.Helper()
	time.Sleep(wait)
	if got := Balance(entries); got != want {
		t.Fatalf("Balance(%v) = %d, want %d", entries, got, want)
	}
}

func TestPost(t *testing.T)      { check(t, 2*time.Second, []int{500}, 500) }
func TestReconcile(t *testing.T) { check(t, 2*time.Second, []int{500, -200}, 300) }
func TestClose(t *testing.T) {
	for _, c := range []struct{ name string; in []int }{{"zero", []int{500, -500}}, {"empty", nil}} {
		t.Run(c.name, func(t *testing.T) { t.Parallel(); check(t, 2500*time.Millisecond, c.in, 0) })
	}
}
G
g commit -qam "Split TestClose into parallel cases"
run 0
git switch -q main
