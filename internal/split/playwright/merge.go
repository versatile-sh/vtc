package playwright

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// BlobSuffix is added to a shard's results path to name the blob report it leaves for MergeReports.
const BlobSuffix = ".zip"

// BlobEnv is the variable that tells Playwright's blob reporter its file.
const BlobEnv = "PLAYWRIGHT_BLOB_OUTPUT_FILE"

const htmlPage = "index.html"

var terminalReporters = []string{"list", "line", "dot", "null", "github"}

// WithBlob adds the blob reporter to the --reporter of a shard's argv.
func WithBlob(argv []string) []string {
	out := slices.Clone(argv)
	for i, a := range out {
		if strings.HasPrefix(a, "--reporter=") {
			out[i] = a + ",blob"
		}
	}
	return out
}

// Holds reports whether p, a plan without the replayed files of shard (from 0), still runs every test of that shard of whole.
func (p Plan) Holds(whole Plan, shard int) bool {
	return len(p.Shards[shard].IDs) == len(whole.Shards[shard].IDs)
}

// Merged returns the config whose reporters MergeReports can run on the blobs of all shards: empty when the config names only reporters of the
// terminal, or the blob reporter itself, or Playwright is older than 1.37.
func (l Listing) Merged() string {
	if !AtLeast(l.Version, 1, 37) || slices.Contains(l.Reporters, "blob") {
		return ""
	}
	if !slices.ContainsFunc(l.Reporters, func(r string) bool { return !slices.Contains(terminalReporters, r) }) {
		return ""
	}
	return l.reach.config
}

// MergeReports runs the reporters of config on the blob reports, each under its name, as npx playwright merge-reports does on a folder of them.
// What the tests attached stays in folder when files, the reports written, hold more than HTML pages, which have copies: JUnit and JSON name it there.
func MergeReports(ctx context.Context, dir string, environ []string, config, folder string, blobs map[string]string, files []string, log io.Writer) error {
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o750); err != nil {
		return err
	}
	for name, path := range blobs {
		if err := place(path, filepath.Join(folder, name+BlobSuffix)); err != nil {
			return err
		}
	}
	if environ != nil {
		environ = append(slices.Clone(environ), "PLAYWRIGHT_HTML_OPEN=never")
	}
	code, err := Execute(ctx, dir, environ, []string{"npx", "playwright", "merge-reports", "--config", config, folder}, log)
	for name := range blobs {
		_ = os.Remove(filepath.Join(folder, name+BlobSuffix))
	}
	if slices.ContainsFunc(files, func(f string) bool { return filepath.Base(f) != htmlPage }) {
		_ = os.Remove(folder)
	} else {
		_ = os.RemoveAll(folder)
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("playwright merge-reports exited %d", code)
	}
	return nil
}

func place(from, to string) error {
	if os.Link(from, to) == nil {
		return nil
	}
	in, err := os.Open(filepath.Clean(from))
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(filepath.Clean(to), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
