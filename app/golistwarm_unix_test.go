//go:build linux || darwin

package app

import (
	"context"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
)

func warmed(t *testing.T, f *listFixture, args ...string) {
	t.Helper()
	if _, err := f.cli.Run(warming(t.Context()), f.dir, "go", append([]string{"list"}, args...)...); err != nil {
		t.Fatalf("warm go list %v: %v", args, err)
	}
}

func taken(t *testing.T, f *listFixture, args ...string) string {
	t.Helper()
	out, err := f.cli.Run(taking(t.Context()), f.dir, "go", append([]string{"list"}, args...)...)
	if err != nil {
		t.Fatalf("go list %v: %v", args, err)
	}
	return string(out)
}

func TestAStepThatWaitsOnAnotherDoesNotTakeAPrefetch(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	f.list("./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("a listing made before the needed step ran was served: go list ran %d times, want 2", n)
	}
}

type blockingSplitter struct {
	port.Splitter
	started   chan string
	cancelled chan string
}

func (b blockingSplitter) Prefetch(ctx context.Context, req port.SplitRequest) {
	b.started <- req.Step.ID
	<-ctx.Done()
	b.cancelled <- req.Step.ID
}

func TestAnUntakenPrefetchIsCancelledAndWaitedFor(t *testing.T) {
	b := blockingSplitter{started: make(chan string, 2), cancelled: make(chan string, 2)}
	env := Env{Dir: t.TempDir(), Registry: Registry{Splitters: map[string]port.Splitter{"blocking": b}}}
	split := &port.Split{By: "blocking"}
	g := port.Gate{Steps: []port.Step{{ID: "a", Split: split}, {ID: "b", Split: split}, {ID: "c", Split: split, Needs: []string{"a"}}}}
	p := prefetchListings(t.Context(), env, g)
	<-b.started
	<-b.started
	p.keep(map[string]bool{"a": true})
	select {
	case id := <-b.cancelled:
		if id != "b" {
			t.Fatalf("cancelled %q, want b: a is planned and c waits on a", id)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a prefetch the plan will not use was not cancelled")
	}
	p.stop()
	select {
	case id := <-b.cancelled:
		if id != "a" {
			t.Fatalf("stop cancelled %q, want a", id)
		}
	default:
		t.Fatal("stop returned before the running prefetch ended")
	}
}

func TestAPrefetchedListingIsTakenOnceAndGoIsAskedOnce(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	if got := taken(t, f, "./..."); got != "m/a\n" {
		t.Fatalf("listing %q, want m/a", got)
	}
	if n := f.lists(); n != 1 {
		t.Fatalf("go list ran %d times for a prefetch and its plan, want 1", n)
	}
	taken(t, f, "./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("a prefetch served twice: go list ran %d times, want 2", n)
	}
}

func TestAPrefetchAnswersOnlyTheSameListing(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	taken(t, f, "-tags=x", "./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("other build flags took the prefetch: go list ran %d times, want 2", n)
	}
}

func TestAnOldPrefetchIsNotServed(t *testing.T) {
	f := newListFixture(t, true)
	at := time.Now()
	f.cli.now = func() time.Time { return at }
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	at = at.Add(warmTTL + time.Second)
	taken(t, f, "./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("a prefetch older than %s was served: go list ran %d times, want 2", warmTTL, n)
	}
}

func TestAPrefetchIsNotServedToAnotherDirectory(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	if _, err := f.cli.Run(taking(context.Background()), f.root, "go", "list", "./..."); err != nil {
		t.Fatal(err)
	}
	if n := f.lists(); n != 2 {
		t.Fatalf("another directory took the prefetch: go list ran %d times, want 2", n)
	}
}
