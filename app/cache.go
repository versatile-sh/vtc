package app

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/versatile-sh/vtc/internal/gobin"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

var cacheOptions = []option{
	jsonOption,
	{[]string{"all"}, "", "clear: also remove the test binaries earlier versions kept in the user cache"},
	cwdOption,
}

var cacheCommand = command{
	name:    "cache",
	args:    "status",
	summary: "Show the test binaries binaries: reuse keeps in .vxc/vtc/testbin.",
	about:   "vtc cache status [--json] prints each store: its build flags, binaries, size and last use, and any store left in the user cache\nby earlier versions. vtc clean deletes them.\nGo-test runs delete stores unused for 7 days and the least recently used over VTC_TESTBIN_MAX_SIZE (default 10G).",
	example: "vtc cache status",
	options: cacheOptions,
}

var cleanCommand = command{
	name:    "clean",
	summary: "Delete this project's .vxc/vtc folder, and with --all the stores earlier versions kept in the user cache.",
	example: "vtc clean --all",
	options: cacheOptions[1:],
	about:   "Deletes this project's whole .vxc/vtc folder (kept test binaries) and prints the bytes freed. --all also deletes the stores\nearlier versions kept in the user cache, never the shinsoku runner's results.",
}

type cacheStoreDoc struct {
	Key      string `json:"key"`
	Flags    string `json:"flags"`
	Binaries int    `json:"binaries"`
	Bytes    int64  `json:"bytes"`
	LastUsed string `json:"last_used"`
}

type cacheDoc struct {
	Dir    string          `json:"dir"`
	Stores []cacheStoreDoc `json:"stores"`
	Legacy []cacheStoreDoc `json:"legacy"`
}

func legacyRoots(environ []string) []string {
	user := vxengine.UserCacheDir(environ)
	if user == "" {
		return nil
	}
	return []string{filepath.Join(user, "vtc", "testbin"), filepath.Join(user, "shinsoku", "testbin")}
}

func cacheCmd(env Env, args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "status" {
		if _, err := parseArgs(cacheCommand, flagSet(cacheCommand), args); err != nil {
			return err
		}
		return badUsage("cache needs status (see vtc help cache)")
	}
	return cacheRun(env, cacheCommand, "status", args[1:], stdout)
}

func cleanCmd(env Env, args []string, stdout io.Writer) error {
	return cacheRun(env, cleanCommand, "clear", args, stdout)
}

func cacheRun(env Env, c command, verb string, args []string, stdout io.Writer) error {
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	all := fs.Bool("all", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage(c.name + " takes no arguments (see vtc help " + c.name + ")")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	local := localTestbin(env.Dir)
	if verb == "status" {
		return cacheStatus(env, local, *asJSON, stdout)
	}
	project := filepath.Dir(local)
	freed := gobin.Freed{Bytes: treeSize(project)}
	if os.RemoveAll(project) != nil {
		return badUsage("cannot remove " + project)
	}
	line := "removed " + project
	if *all {
		var old gobin.Freed
		for _, root := range legacyRoots(env.Environ) {
			old = old.Add(gobin.Clear(root))
		}
		freed = freed.Add(old)
		line += " and " + plural(old.Stores, "test binary store") + " of the user cache"
	}
	fmt.Fprintf(stdout, "%s, freed %s\n", line, sizeText(freed.Bytes))
	return nil
}

func treeSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func storeDocs(infos []gobin.Info) []cacheStoreDoc {
	out := []cacheStoreDoc{}
	for _, i := range infos {
		out = append(out, cacheStoreDoc{Key: i.Key, Flags: i.Flags, Binaries: i.Binaries, Bytes: i.Bytes, LastUsed: i.Used.UTC().Format(time.RFC3339)})
	}
	return out
}

func cacheStatus(env Env, local string, asJSON bool, stdout io.Writer) error {
	doc := cacheDoc{Dir: local, Stores: storeDocs(gobin.Inspect(local)), Legacy: []cacheStoreDoc{}}
	var roots []string
	for _, root := range legacyRoots(env.Environ) {
		for _, d := range storeDocs(gobin.Inspect(root)) {
			doc.Legacy = append(doc.Legacy, d)
			roots = append(roots, root)
		}
	}
	if asJSON {
		return printJSON(stdout, doc)
	}
	fmt.Fprintf(stdout, "%s: %s\n", local, plural(len(doc.Stores), "test binary store"))
	for _, s := range doc.Stores {
		fmt.Fprintf(stdout, "  %s  %s  %s  last used %s  flags %q\n", s.Key, plural(s.Binaries, "binary"), sizeText(s.Bytes), s.LastUsed, s.Flags)
	}
	for i, s := range doc.Legacy {
		fmt.Fprintf(stdout, "user cache %s: %s  %s  last used %s (vtc clean --all removes it)\n", filepath.Join(roots[i], s.Key), plural(s.Binaries, "binary"), sizeText(s.Bytes), s.LastUsed)
	}
	return nil
}

func sizeText(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}
