package playwright

import (
	"encoding/json"
	"slices"
	"testing"
)

func baseURLs(urls ...string) func(func(string)) {
	return func(yield func(string)) {
		for _, u := range urls {
			yield(u)
		}
	}
}

func TestOriginsOfReadsTheBaseURLsAndTheWebServers(t *testing.T) {
	got := originsOf(json.RawMessage(`[{"command":"a","port":4000},{"command":"b","url":"https://app.test:8443/health"}]`), baseURLs("http://app.test/x", ""))
	want := []string{"http://127.0.0.1:4000", "http://app.test", "http://localhost:4000", "https://app.test:8443"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestOriginsOfIsEmptyWhenTheConfigNamesNone(t *testing.T) {
	if got := originsOf(nil, baseURLs("", "not a url")); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := originsOf(json.RawMessage(`{"command":"serve"}`), baseURLs()); len(got) != 0 {
		t.Fatalf("a webServer with no url or port names no origin: %v", got)
	}
}
