// Package cover learns which application source files each Playwright spec exercised, from the scripts its browser pages loaded,
// and answers which specs a change to those files reaches. Anything it cannot place widens to every spec.
package cover

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// EnvDir names the directory the preload writes its raw records to; the preload does nothing without it.
const EnvDir = "SHINSOKU_PW_COVERAGE"

// EnvOrigins lists, comma separated, the origins the application under test is served from; a frame of another origin runs none of its code.
const EnvOrigins = "SHINSOKU_PW_ORIGINS"

func originsValue(origins []string) string {
	keep := make([]string, 0, len(origins))
	for _, o := range origins {
		if o != "" && !strings.ContainsAny(o, ",'\"\\$`\n ") {
			keep = append(keep, o)
		}
	}
	return strings.Join(keep, ",")
}

//go:embed collect.cjs
var preload []byte

// Preload writes the collector script under dir, named by its content, and returns its absolute path.
func Preload(dir string) (string, error) {
	sum := sha256.Sum256(preload)
	path := filepath.Join(dir, "collect-"+hex.EncodeToString(sum[:6])+".cjs")
	if have, err := os.ReadFile(filepath.Clean(path)); err == nil && string(have) == string(preload) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "collect-*.tmp")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(preload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}

// Environ returns environ with the preload appended to NODE_OPTIONS, keeping what was there, and the raw directory set.
func Environ(environ []string, script, raw string, origins ...string) []string {
	opt := `--require="` + script + `"`
	out := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		switch {
		case strings.HasPrefix(kv, EnvDir+"="), strings.HasPrefix(kv, EnvOrigins+"="):
		case strings.HasPrefix(kv, "NODE_OPTIONS="):
			if old := strings.TrimPrefix(kv, "NODE_OPTIONS="); old != "" {
				opt = old + " " + opt
			}
		default:
			out = append(out, kv)
		}
	}
	out = append(out, "NODE_OPTIONS="+opt, EnvDir+"="+raw)
	if v := originsValue(origins); v != "" {
		out = append(out, EnvOrigins+"="+v)
	}
	return out
}

// ShellPrefix is the shell words that give one command the preload, for a step run as a shell string; raw is a shell expression.
func ShellPrefix(script, raw string, origins ...string) string {
	inner := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(script)
	prefix := ""
	if v := originsValue(origins); v != "" {
		prefix = EnvOrigins + "='" + v + "' "
	}
	return prefix + EnvDir + "=" + raw + ` NODE_OPTIONS="${NODE_OPTIONS:+$NODE_OPTIONS }--require=\"` + inner + `\""`
}

type rawRecord struct {
	Spec    string      `json:"spec"`
	Partial bool        `json:"partial"`
	Scripts []rawScript `json:"scripts"`
}

type rawScript struct {
	URL     string   `json:"url"`
	Sources []string `json:"sources"`
	SHA     string   `json:"sha"`
}

// Served is a script a page loaded: its URL and the SHA-256 of its source.
type Served struct {
	URL string
	SHA string
}

// Learned is what a full run exercised: the sources of each clean spec, by absolute spec path, the URLs of the scripts its pages loaded,
// the scripts all pages loaded with their digests, and why nothing may be recorded, when so.
type Learned struct {
	Specs  map[string][]string
	Loaded map[string][]string
	Left   map[string]string
	Served []Served
	Reason string
}

// Learn reads the raw directories of one full run. A spec with a partial record, a record with no spec, or no record at all is left out
// (Reason set only when no record can be trusted); sources are placed relative to root.
func Learn(root string, raws []string) (Learned, error) {
	out := Learned{Specs: map[string][]string{}, Loaded: map[string][]string{}, Left: map[string]string{}}
	sources := map[string]map[string]bool{}
	urls := map[string]map[string]bool{}
	partial := map[string]bool{}
	read := 0
	files := &tree{root: root, memo: map[string][]string{}}
	inside := map[string]bool{}
	served := map[Served]bool{}
	for _, dir := range raws {
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return Learned{}, err
		}
		for _, f := range files {
			rec, err := readRaw(f)
			if err != nil {
				out.Reason = fmt.Sprintf("a coverage record is unreadable: %v", err)
				return Learned{Reason: out.Reason}, nil
			}
			read++
			if rec.Spec == "" {
				return Learned{Reason: "a page was used outside a test, so its scripts cannot be given to a spec"}, nil
			}
			if rec.Partial {
				partial[rec.Spec] = true
			}
			set := sources[rec.Spec]
			if set == nil {
				set = map[string]bool{}
				sources[rec.Spec] = set
			}
			if urls[rec.Spec] == nil {
				urls[rec.Spec] = map[string]bool{}
			}
			for _, s := range rec.Scripts {
				served[Served{URL: s.URL, SHA: s.SHA}] = true
				urls[rec.Spec][s.URL] = true
				ids, rel := scriptIDs(root, s)
				for _, id := range ids {
					set[id] = true
				}
				for _, id := range rel {
					inside[id] = true
				}
			}
		}
	}
	if read == 0 {
		return Learned{Reason: "the run left no coverage record: the collector did not start in a Playwright worker"}, nil
	}
	files.bundlerDir(inside)
	for s := range served {
		out.Served = append(out.Served, s)
	}
	sort.Slice(out.Served, func(i, j int) bool {
		return out.Served[i].URL+out.Served[i].SHA < out.Served[j].URL+out.Served[j].SHA
	})
	for spec, set := range sources {
		if partial[spec] || len(set) == 0 {
			out.Left[spec] = "partial record: a worker, a service worker or a page the collector could not follow"
			if !partial[spec] {
				out.Left[spec] = "the collector saw no script"
			}
			continue
		}
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		out.Specs[spec] = files.settle(ids)
		for u := range urls[spec] {
			out.Loaded[spec] = append(out.Loaded[spec], u)
		}
		sort.Strings(out.Loaded[spec])
	}
	return out, nil
}

func scriptIDs(root string, s rawScript) (ids, inside []string) {
	refs := s.Sources
	if len(refs) == 0 {
		refs = []string{s.URL}
	}
	for _, r := range refs {
		id, ok := Place(root, r)
		if !ok {
			continue
		}
		ids = append(ids, id)
		if bundlerRelative(r) {
			inside = append(inside, id)
		}
	}
	return ids, inside
}

func bundlerRelative(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, ".") || filepath.IsAbs(ref) {
		return false
	}
	u, err := url.Parse(ref)
	return err == nil && len(u.Scheme) < 2
}

func readRaw(path string) (rawRecord, error) {
	var rec rawRecord
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return rec, err
	}
	return rec, json.Unmarshal(data, &rec)
}
