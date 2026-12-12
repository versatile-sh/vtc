//go:build linux || darwin

package app

import (
	"context"
	"testing"
	"time"
)

func warmed(t *testing.T, f *listFixture, args ...string) {
	t.Helper()
	if _, err := f.cli.Run(warming(t.Context()), f.dir, "go", append([]string{"list"}, args...)...); err != nil {
		t.Fatalf("warm go list %v: %v", args, err)
	}
}

func TestAPrefetchedListingIsTakenOnceAndGoIsAskedOnce(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	if got := f.list("./..."); got != "m/a\n" {
		t.Fatalf("listing %q, want m/a", got)
	}
	if n := f.lists(); n != 1 {
		t.Fatalf("go list ran %d times for a prefetch and its plan, want 1", n)
	}
	f.list("./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("a prefetch served twice: go list ran %d times, want 2", n)
	}
}

func TestAPrefetchAnswersOnlyTheSameListing(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	f.list("-tags=x", "./...")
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
	f.list("./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("a prefetch older than %s was served: go list ran %d times, want 2", warmTTL, n)
	}
}

func TestAPrefetchIsNotServedToAnotherDirectory(t *testing.T) {
	f := newListFixture(t, true)
	f.cli.warm = newListWarm()
	warmed(t, f, "./...")
	if _, err := f.cli.Run(context.Background(), f.root, "go", "list", "./..."); err != nil {
		t.Fatal(err)
	}
	if n := f.lists(); n != 2 {
		t.Fatalf("another directory took the prefetch: go list ran %d times, want 2", n)
	}
}
