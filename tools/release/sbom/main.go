// Command sbom writes the third-party notices and the SPDX 2.3 and CycloneDX 1.6 documents of a vtc release, from the
// build info and symbol tables of the released binaries, and refuses a licence or a copied code it cannot account for.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	product      = "vtc"
	repo         = "github.com/versatile-sh/vtc"
	copyright    = "Copyright (c) 2026 versatile.sh"
	supplierNote = "The supplier of a third-party component is its module path namespace, not a verified legal entity."
)

var firstParty = []string{"github.com/versatile-sh/vtc", "github.com/versatile-sh/vxc", "vxc.versatile.sh"}

var allowed = map[string]bool{"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true, "ISC": true, "Unlicense": true, "0BSD": true}

var (
	licenceName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|unlicense)([-._].*)?$`)
	noticeName  = regexp.MustCompile(`(?i)^notice([-._].*)?$`)
	sourceExt   = regexp.MustCompile(`(?i)\.(go|ts|tsx|js|mjs|cjs|json|sh|py|rs|yml|yaml|toml|svg|css|html)$`)
	leading     = regexp.MustCompile(`(?m)^[\s>#*/]+`)
	space       = regexp.MustCompile(`\s+`)
	copyLine    = regexp.MustCompile(`(?m)^//\s*Copyright\b.*$`)
	idChars     = regexp.MustCompile(`[^A-Za-z0-9.-]`)
)

type module struct {
	Path, Version, Sum string
	Platforms          []string
	Licence            string
	Files              []string
	Dir                string
}

type copied struct {
	Package  string `json:"package"`
	Origin   string `json:"origin"`
	Version  string `json:"version"`
	Licence  string `json:"licence"`
	Supplier string `json:"supplier"`
	Text     string `json:"licence_text"`
	linkedBy []string
}

type binary struct {
	Platform, Name, SHA256, Main, Go string
	Settings                         map[string]string
	Deps                             []string
	symbols                          []string
}

type release struct {
	Version   string
	Created   string
	Go        string
	Archives  map[string]string
	Binaries  []*binary
	Modules   map[string]*module
	First     map[string]*module
	Copied    []*copied
	Platforms []string
}

type options struct {
	version, src, modcache, goroot, stage, dist, platform, copiedPath, wantGo string
	epoch                                                                     int64
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sbom:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) < 1 {
		return errors.New("usage: sbom check|notices|documents [flags]")
	}
	set := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var o options
	set.StringVar(&o.version, "version", "", "release version without the v")
	set.StringVar(&o.src, "src", "", "the source tree the binaries were built from")
	set.StringVar(&o.modcache, "modcache", "", "the GOMODCACHE the binaries were built from")
	set.StringVar(&o.goroot, "goroot", "", "GOROOT of the toolchain that built the binaries")
	set.StringVar(&o.stage, "stage", "", "folder that holds one vtc_<version>_<os>_<arch> folder per platform")
	set.StringVar(&o.dist, "dist", "", "folder that holds the archives; the documents are written here")
	set.StringVar(&o.platform, "platform", "", "the <os>_<arch> whose notices to print; every platform when empty")
	set.StringVar(&o.copiedPath, "copied", "", "the copied-code manifest; tools/release/copied-code.json of -src by default")
	set.StringVar(&o.wantGo, "go", "", "the Go version every binary must be built with, such as go1.27.5")
	set.Int64Var(&o.epoch, "epoch", 0, "creation time in Unix seconds, the tag commit time for a reproducible document")
	if err := set.Parse(args[1:]); err != nil {
		return err
	}
	if o.version == "" || o.src == "" || o.modcache == "" || o.stage == "" {
		return errors.New("sbom needs -version, -src, -modcache and -stage")
	}
	if o.copiedPath == "" {
		o.copiedPath = filepath.Join(o.src, "tools", "release", "copied-code.json")
	}
	r, err := load(ctx, o)
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		fmt.Fprintf(stdout, "sbom: %d platforms, %d third-party modules, %d first-party modules, %d copied components, all licences allowed\n",
			len(r.Platforms), len(r.Modules), len(r.First), len(linked(r)))
		return nil
	case "notices":
		if o.goroot == "" {
			return errors.New("sbom notices needs -goroot")
		}
		return writeNotices(stdout, r, o.goroot)
	case "documents":
		if o.dist == "" {
			return errors.New("sbom documents needs -dist")
		}
		r.Created = time.Unix(o.epoch, 0).UTC().Format(time.RFC3339)
		if r.Archives, err = archives(o.dist, o.version, r.Platforms); err != nil {
			return err
		}
		return writeDocuments(r, o.dist)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func isFirstParty(p string) bool {
	return slices.ContainsFunc(firstParty, func(f string) bool { return p == f || strings.HasPrefix(p, f+"/") })
}

func binaryName(plat string) string {
	if strings.HasPrefix(plat, "windows_") {
		return product + ".exe"
	}
	return product
}

func stageDir(o options, plat string) string {
	return filepath.Join(o.stage, product+"_"+o.version+"_"+plat)
}

func load(ctx context.Context, o options) (*release, error) {
	r := &release{Version: "v" + o.version, Modules: map[string]*module{}, First: map[string]*module{}}
	dirs, err := filepath.Glob(filepath.Join(o.stage, product+"_"+o.version+"_*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		plat := strings.TrimPrefix(filepath.Base(d), product+"_"+o.version+"_")
		if o.platform != "" && plat != o.platform {
			continue
		}
		r.Platforms = append(r.Platforms, plat)
		b, err := readBinary(ctx, filepath.Join(d, binaryName(plat)), plat)
		if err != nil {
			return nil, err
		}
		if r.Go == "" {
			r.Go = b.Go
		} else if r.Go != b.Go {
			return nil, fmt.Errorf("%s was built with %s, not %s", plat, b.Go, r.Go)
		}
		r.Binaries = append(r.Binaries, b)
	}
	if len(r.Binaries) == 0 {
		return nil, fmt.Errorf("no binaries under %s for version %s", o.stage, o.version)
	}
	if o.wantGo != "" && r.Go != o.wantGo {
		return nil, fmt.Errorf("the binaries were built with %s, not %s", r.Go, o.wantGo)
	}
	for _, b := range r.Binaries {
		if err := r.addModules(b, o); err != nil {
			return nil, err
		}
	}
	for _, m := range append(sortedModules(r.Modules), sortedModules(r.First)...) {
		if !allowedExpr(m.Licence) {
			return nil, fmt.Errorf("%s@%s: licence %q is not allowed (permissive licences only)", m.Path, m.Version, m.Licence)
		}
	}
	if r.Copied, err = loadCopied(o.copiedPath); err != nil {
		return nil, err
	}
	linkCopied(r)
	return r, unlisted(r)
}

func (r *release) addModules(b *binary, o options) error {
	info, err := buildinfo.ReadFile(filepath.Join(stageDir(o, b.Platform), binaryName(b.Platform)))
	if err != nil {
		return err
	}
	mods := append([]*debug.Module{&info.Main}, info.Deps...)
	for _, d := range mods {
		m := d
		if d.Replace != nil {
			m = d.Replace
		}
		key := m.Path + "@" + m.Version
		b.Deps = append(b.Deps, key)
		set := r.Modules
		if isFirstParty(m.Path) {
			set = r.First
		}
		e := set[key]
		if e == nil {
			e = &module{Path: m.Path, Version: m.Version, Sum: m.Sum, Dir: filepath.Join(o.modcache, escape(m.Path)+"@"+m.Version)}
			if m.Path == info.Main.Path {
				if _, err := os.Stat(e.Dir); err != nil {
					e.Dir = o.src
				}
			}
			e.Licence, e.Files = licenceOf(e.Dir)
			set[key] = e
		}
		if !slices.Contains(e.Platforms, b.Platform) {
			e.Platforms = append(e.Platforms, b.Platform)
		}
	}
	return nil
}

func readBinary(ctx context.Context, file, plat string) (*binary, error) {
	info, err := buildinfo.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	b := &binary{Platform: plat, Name: filepath.Base(file), Main: info.Main.Path, Go: info.GoVersion, Settings: map[string]string{}}
	for _, s := range info.Settings {
		b.Settings[s.Key] = s.Value
	}
	if b.SHA256, err = fileSum(file); err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(ctx, "go", "tool", "nm", file).Output()
	if err != nil {
		return nil, fmt.Errorf("go tool nm %s: %w", file, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			b.symbols = append(b.symbols, f[len(f)-1])
		}
	}
	return b, nil
}

func (b *binary) links(pkg string) bool {
	return slices.ContainsFunc(b.symbols, func(s string) bool {
		return strings.HasPrefix(s, pkg+".") || strings.HasPrefix(s, pkg+"/")
	})
}

func fileSum(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:]), nil
}

func escape(p string) string {
	var b strings.Builder
	for _, r := range p {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func identify(text string) []string {
	t := strings.ToLower(strings.TrimSpace(space.ReplaceAllString(leading.ReplaceAllString(text, ""), " ")))
	found := map[string]bool{}
	has := strings.Contains
	if regexp.MustCompile(`gnu (affero )?general public license|gnu lesser general public license|gnu library general public license`).MatchString(t) {
		found["GPL-family"] = true
	}
	if has(t, "mozilla public license") {
		found["MPL"] = true
	}
	if regexp.MustCompile(`eclipse public license|common development and distribution license|server side public license|commons clause`).MatchString(t) {
		found["copyleft-other"] = true
	}
	if has(t, "apache license") && has(t, "version 2.0") {
		found["Apache-2.0"] = true
	}
	if has(t, "permission is hereby granted, free of charge") && has(t, "without limitation the rights to use") {
		found["MIT"] = true
	}
	if regexp.MustCompile(`permission to use, copy, modify, (and/or )?distribute this software for any purpose with or without fee`).MatchString(t) {
		if has(t, "provided that the above copyright notice and this permission notice appear in all copies") {
			found["ISC"] = true
		} else {
			found["0BSD"] = true
		}
	}
	if has(t, "redistribution and use in source and binary forms, with or without modification") {
		if regexp.MustCompile(`neither the name|endorse or promote|used to endorse`).MatchString(t) {
			found["BSD-3-Clause"] = true
		} else {
			found["BSD-2-Clause"] = true
		}
	}
	if has(t, "this is free and unencumbered software released into the public domain") {
		found["Unlicense"] = true
	}
	ids := make([]string, 0, len(found))
	for k := range found {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

func licenceFiles(dir string, match *regexp.Regexp) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && match.MatchString(e.Name()) && !sourceExt.MatchString(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func licenceOf(dir string) (string, []string) {
	files := licenceFiles(dir, licenceName)
	ids := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, id := range identify(string(data)) {
			ids[id] = true
		}
	}
	if len(ids) == 0 {
		return "NOASSERTION", files
	}
	list := make([]string, 0, len(ids))
	for k := range ids {
		list = append(list, k)
	}
	sort.Strings(list)
	return strings.Join(list, " AND "), files
}

func allowedExpr(expr string) bool {
	for _, id := range strings.Split(expr, " AND ") {
		if !allowed[id] {
			return false
		}
	}
	return true
}

func loadCopied(path string) ([]*copied, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Components []*copied `json:"components"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, c := range doc.Components {
		if c.Package == "" || c.Origin == "" || !allowedExpr(c.Licence) {
			return nil, fmt.Errorf("%s: %q needs a package, an origin and an allowed licence", path, c.Package)
		}
	}
	return doc.Components, nil
}

func linkCopied(r *release) {
	for _, c := range r.Copied {
		for _, b := range r.Binaries {
			if b.links(c.Package) && !slices.Contains(c.linkedBy, b.Platform) {
				c.linkedBy = append(c.linkedBy, b.Platform)
			}
		}
	}
}

func unlisted(r *release) error {
	var problems []string
	for _, m := range sortedModules(r.First) {
		marks, err := thirdPartyMarks(m.Dir)
		if err != nil {
			return err
		}
		for _, mark := range marks {
			pkg := m.Path
			if mark.dir != "." {
				pkg += "/" + mark.dir
			}
			if !slices.ContainsFunc(r.Binaries, func(b *binary) bool { return b.links(pkg) }) {
				continue
			}
			if slices.ContainsFunc(r.Copied, func(c *copied) bool { return pkg == c.Package || strings.HasPrefix(pkg, c.Package+"/") }) {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s (%s)", pkg, mark.why))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("linked packages hold third-party code that tools/release/copied-code.json does not list:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

type mark struct{ dir, why string }

func thirdPartyMarks(root string) ([]mark, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	fsys := rt.FS()
	var out []mark
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == "." {
				return nil
			}
			if d.Name() == "testdata" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			if _, err := fs.Stat(fsys, path.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			}
			return nil
		}
		dir := path.Dir(p)
		switch {
		case dir != "." && licenceName.MatchString(d.Name()) && !sourceExt.MatchString(d.Name()):
			out = append(out, mark{dir, "licence file " + d.Name()})
		case strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go"):
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			for _, line := range copyLine.FindAllString(string(data), -1) {
				if !strings.Contains(line, "Versatile") && !strings.Contains(line, "versatile.sh") {
					out = append(out, mark{dir, d.Name() + ": " + strings.TrimSpace(strings.TrimPrefix(line, "//"))})
					break
				}
			}
		}
		return nil
	})
	return out, err
}

func linked(r *release) []*copied {
	var out []*copied
	for _, c := range r.Copied {
		if len(c.linkedBy) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func sortedModules(set map[string]*module) []*module {
	out := make([]*module, 0, len(set))
	for _, m := range set {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path+"@"+out[i].Version < out[j].Path+"@"+out[j].Version })
	return out
}

func writeNotices(w io.Writer, r *release, goroot string) error {
	var b bytes.Buffer
	rule := strings.Repeat("=", 80)
	scope := strings.Join(r.Platforms, ", ")
	fmt.Fprintf(&b, "Third-party software in %s %s (%s)\n\n", product, r.Version, scope)
	fmt.Fprintf(&b, "The %s binary links the Go standard library, the modules below and the upstream code copied into them that is\n", product)
	fmt.Fprintf(&b, "listed last. Each section reproduces the licence and NOTICE files as their authors ship them.\n")
	section := func(title string, files []string) error {
		fmt.Fprintf(&b, "\n%s\n%s\n%s\n", rule, title, rule)
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "\n--- %s ---\n\n%s\n", filepath.Base(f), strings.TrimRight(string(data), "\n"))
		}
		return nil
	}
	goLicence := filepath.Join(goroot, "LICENSE")
	if err := section("Go standard library "+r.Go+" (BSD-3-Clause)", []string{goLicence}); err != nil {
		return err
	}
	for _, set := range []map[string]*module{r.First, r.Modules} {
		for _, m := range sortedModules(set) {
			files := append(slices.Clone(m.Files), licenceFiles(m.Dir, noticeName)...)
			if err := section(m.Path+" "+m.Version+" ("+m.Licence+")", files); err != nil {
				return err
			}
		}
	}
	for _, c := range linked(r) {
		files := []string{goLicence}
		if c.Text != "goroot" {
			files = nil
		}
		if err := section(c.Package+" (copied code of "+c.Origin+", "+c.Licence+")", files); err != nil {
			return err
		}
	}
	_, err := w.Write(b.Bytes())
	return err
}

func archiveName(version, plat string) string {
	if strings.HasPrefix(plat, "windows_") {
		return product + "_" + version + "_" + plat + ".zip"
	}
	return product + "_" + version + "_" + plat + ".tar.gz"
}

func archives(dist, version string, plats []string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range plats {
		sum, err := fileSum(filepath.Join(dist, archiveName(version, p)))
		if err != nil {
			return nil, err
		}
		out[p] = sum
	}
	return out, nil
}

func supplier(p string) string {
	if isFirstParty(p) {
		return "Versatile"
	}
	parts := strings.Split(p, "/")
	switch {
	case slices.Contains([]string{"github.com", "gitlab.com", "codeberg.org", "bitbucket.org"}, parts[0]) && len(parts) > 1:
		return parts[0] + "/" + parts[1]
	case strings.HasPrefix(p, "golang.org/x/"):
		return "golang.org/x"
	}
	return parts[0]
}

func purl(p, v string) string {
	return "pkg:golang/" + strings.ReplaceAll(url.PathEscape(p), "%2F", "/") + "@" + url.PathEscape(v)
}

func spdxID(s string) string {
	return "SPDXRef-" + idChars.ReplaceAllString(s, "-")
}

func uuidOf(parts ...string) string {
	s := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	s[6] = s[6]&0x0f | 0x50
	s[8] = s[8]&0x3f | 0x80
	h := hex.EncodeToString(s[:16])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func writeDocuments(r *release, dist string) error {
	spdx, err := spdxDocument(r)
	if err != nil {
		return err
	}
	cdx, err := cdxDocument(r)
	if err != nil {
		return err
	}
	base := filepath.Join(dist, product+"_"+strings.TrimPrefix(r.Version, "v")+"_sbom")
	if err := os.WriteFile(base+".spdx.json", spdx, 0o600); err != nil {
		return err
	}
	return os.WriteFile(base+".cdx.json", cdx, 0o600)
}

type obj = map[string]any

func marshal(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", " ")
	return append(data, '\n'), err
}

func spdxLicence(expr string) string {
	if allowedExpr(expr) {
		return expr
	}
	return "NOASSERTION"
}

func modulePackage(m *module, sup string) obj {
	licence, conclusion, text := spdxLicence(m.Licence), "NOASSERTION", "NOASSERTION"
	if isFirstParty(m.Path) {
		conclusion, text = licence, copyright
	}
	return obj{
		"SPDXID": spdxID("mod-" + m.Path + "@" + m.Version), "name": m.Path, "versionInfo": m.Version, "supplier": "Organization: " + sup,
		"downloadLocation": "https://proxy.golang.org/" + escape(m.Path) + "/@v/" + m.Version + ".zip", "filesAnalyzed": false,
		"licenseConcluded": conclusion, "licenseDeclared": licence, "copyrightText": text, "primaryPackagePurpose": "LIBRARY",
		"externalRefs": []obj{{"referenceCategory": "PACKAGE-MANAGER", "referenceType": "purl", "referenceLocator": purl(m.Path, m.Version)}},
		"comment":      "go.sum " + strOr(m.Sum, "none (built from the source tree)") + "; platforms " + strings.Join(m.Platforms, ","),
	}
}

func strOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func spdxDocument(r *release) ([]byte, error) {
	root := "SPDXRef-" + product
	pkgs := []obj{{
		"SPDXID": root, "name": product, "versionInfo": r.Version, "supplier": "Organization: Versatile", "originator": "Organization: Versatile",
		"downloadLocation": "https://" + repo + "/releases/tag/" + r.Version, "filesAnalyzed": false,
		"licenseConcluded": "MIT", "licenseDeclared": "MIT", "copyrightText": copyright, "primaryPackagePurpose": "APPLICATION",
		"externalRefs": []obj{{"referenceCategory": "PACKAGE-MANAGER", "referenceType": "purl", "referenceLocator": "pkg:github/versatile-sh/" + product + "@" + r.Version}},
	}}
	rels := []obj{{"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES", "relatedSpdxElement": root}}
	ver := strings.TrimPrefix(r.Version, "v")
	for _, p := range r.Platforms {
		name := archiveName(ver, p)
		aid := spdxID("archive-" + p)
		pkgs = append(pkgs, obj{
			"SPDXID": aid, "name": name, "versionInfo": r.Version, "supplier": "Organization: Versatile",
			"downloadLocation": "https://" + repo + "/releases/download/" + r.Version + "/" + name, "filesAnalyzed": false,
			"checksums": []obj{{"algorithm": "SHA256", "checksumValue": r.Archives[p]}}, "licenseConcluded": "MIT", "licenseDeclared": "MIT",
			"copyrightText": copyright, "primaryPackagePurpose": "ARCHIVE",
		})
		rels = append(rels, obj{"spdxElementId": root, "relationshipType": "CONTAINS", "relatedSpdxElement": aid})
	}
	for _, b := range r.Binaries {
		bid := spdxID("bin-" + b.Platform + "-" + b.Name)
		pkgs = append(pkgs, obj{
			"SPDXID": bid, "name": b.Name, "versionInfo": r.Version, "supplier": "Organization: Versatile", "downloadLocation": "NOASSERTION",
			"filesAnalyzed": false, "checksums": []obj{{"algorithm": "SHA256", "checksumValue": b.SHA256}}, "licenseConcluded": "NOASSERTION",
			"licenseDeclared": "MIT", "copyrightText": "NOASSERTION", "primaryPackagePurpose": "APPLICATION",
			"comment": fmt.Sprintf("%s, main package %s, built with %s, -trimpath=%s, CGO_ENABLED=%s", b.Platform, b.Main, b.Go, b.Settings["-trimpath"], b.Settings["CGO_ENABLED"]),
		})
		rels = append(rels, obj{"spdxElementId": spdxID("archive-" + b.Platform), "relationshipType": "CONTAINS", "relatedSpdxElement": bid})
		for _, d := range b.Deps {
			rels = append(rels, obj{"spdxElementId": bid, "relationshipType": "STATIC_LINK", "relatedSpdxElement": spdxID("mod-" + d)})
		}
		rels = append(rels, obj{"spdxElementId": bid, "relationshipType": "STATIC_LINK", "relatedSpdxElement": "SPDXRef-stdlib"})
		for _, c := range linked(r) {
			if slices.Contains(c.linkedBy, b.Platform) {
				rels = append(rels, obj{"spdxElementId": bid, "relationshipType": "STATIC_LINK", "relatedSpdxElement": spdxID("copied-" + c.Package)})
			}
		}
	}
	for _, m := range sortedModules(r.First) {
		pkgs = append(pkgs, modulePackage(m, "Versatile"))
	}
	for _, m := range sortedModules(r.Modules) {
		pkgs = append(pkgs, modulePackage(m, supplier(m.Path)))
	}
	for _, c := range linked(r) {
		pkgs = append(pkgs, obj{
			"SPDXID": spdxID("copied-" + c.Package), "name": c.Origin, "versionInfo": strOr(c.Version, "NOASSERTION"),
			"supplier": "Organization: " + strOr(c.Supplier, "NOASSERTION"), "downloadLocation": "NOASSERTION", "filesAnalyzed": false,
			"licenseConcluded": "NOASSERTION", "licenseDeclared": spdxLicence(c.Licence), "copyrightText": "NOASSERTION", "primaryPackagePurpose": "SOURCE",
			"comment": "upstream code copied into " + c.Package + ", linked on " + strings.Join(c.linkedBy, ",") + " (tools/release/copied-code.json)",
		})
	}
	pkgs = append(pkgs, obj{
		"SPDXID": "SPDXRef-stdlib", "name": "stdlib", "versionInfo": r.Go, "supplier": "Organization: golang.org", "downloadLocation": "https://go.dev/dl/",
		"filesAnalyzed": false, "licenseConcluded": "NOASSERTION", "licenseDeclared": "BSD-3-Clause", "copyrightText": "Copyright 2009 The Go Authors",
		"primaryPackagePurpose": "LIBRARY",
		"externalRefs":          []obj{{"referenceCategory": "PACKAGE-MANAGER", "referenceType": "purl", "referenceLocator": "pkg:golang/stdlib@" + r.Go}},
	})
	doc := obj{
		"spdxVersion": "SPDX-2.3", "dataLicense": "CC0-1.0", "SPDXID": "SPDXRef-DOCUMENT", "name": product + "-" + r.Version,
		"documentNamespace": "https://" + repo + "/releases/" + r.Version + "/spdx/" + uuidOf("spdx", r.Version, r.Archives[r.Platforms[0]]),
		"creationInfo": obj{
			"created": r.Created, "creators": []string{"Organization: Versatile", "Tool: " + product + " tools/release/sbom"},
			"comment": "Modules come from the build info of each released binary; copied upstream code from tools/release/copied-code.json, counted when a binary's symbol table holds its package. " + supplierNote,
		},
		"documentDescribes": []string{root}, "packages": pkgs, "relationships": rels,
	}
	return marshal(doc)
}

func cdxLicences(expr string) []obj {
	if expr == "" || expr == "NOASSERTION" {
		return []obj{}
	}
	if !allowedExpr(expr) {
		return []obj{{"license": obj{"name": expr}}}
	}
	if !strings.Contains(expr, " AND ") {
		return []obj{{"license": obj{"id": expr}}}
	}
	return []obj{{"expression": expr}}
}

func cdxDocument(r *release) ([]byte, error) {
	ver := strings.TrimPrefix(r.Version, "v")
	var comps []obj
	deps := map[string][]string{}
	for _, p := range r.Platforms {
		ref := "archive:" + p
		comps = append(comps, obj{"type": "file", "bom-ref": ref, "name": archiveName(ver, p), "version": r.Version,
			"supplier": obj{"name": "Versatile"}, "hashes": []obj{{"alg": "SHA-256", "content": r.Archives[p]}}})
		deps[product] = append(deps[product], ref)
	}
	for _, b := range r.Binaries {
		ref := "bin:" + b.Platform + ":" + b.Name
		comps = append(comps, obj{"type": "application", "bom-ref": ref, "name": b.Name, "version": r.Version, "supplier": obj{"name": "Versatile"},
			"licenses": []obj{{"license": obj{"id": "MIT"}}}, "hashes": []obj{{"alg": "SHA-256", "content": b.SHA256}},
			"properties": []obj{{"name": "platform", "value": b.Platform}, {"name": "go:toolchain", "value": b.Go}, {"name": "go:main", "value": b.Main},
				{"name": "go:build:-trimpath", "value": b.Settings["-trimpath"]}, {"name": "go:build:CGO_ENABLED", "value": b.Settings["CGO_ENABLED"]}}})
		deps["archive:"+b.Platform] = append(deps["archive:"+b.Platform], ref)
		for _, d := range b.Deps {
			p, v, _ := strings.Cut(d, "@")
			deps[ref] = append(deps[ref], purl(p, v))
		}
		deps[ref] = append(deps[ref], "pkg:golang/stdlib@"+r.Go)
		for _, c := range linked(r) {
			if slices.Contains(c.linkedBy, b.Platform) {
				deps[ref] = append(deps[ref], "copied:"+c.Package)
			}
		}
	}
	for _, set := range []map[string]*module{r.First, r.Modules} {
		for _, m := range sortedModules(set) {
			comps = append(comps, obj{"type": "library", "bom-ref": purl(m.Path, m.Version), "name": m.Path, "version": m.Version, "purl": purl(m.Path, m.Version),
				"scope": "required", "supplier": obj{"name": supplier(m.Path)}, "licenses": cdxLicences(m.Licence),
				"properties": []obj{{"name": "go:sum", "value": strOr(m.Sum, "none")}, {"name": "platforms", "value": strings.Join(m.Platforms, ",")}}})
		}
	}
	for _, c := range linked(r) {
		comps = append(comps, obj{"type": "library", "bom-ref": "copied:" + c.Package, "name": c.Origin, "version": strOr(c.Version, "NOASSERTION"),
			"scope": "required", "supplier": obj{"name": strOr(c.Supplier, "NOASSERTION")}, "licenses": cdxLicences(c.Licence),
			"pedigree":   obj{"notes": "upstream code copied into " + c.Package + " (tools/release/copied-code.json)"},
			"properties": []obj{{"name": "go:package", "value": c.Package}, {"name": "platforms", "value": strings.Join(c.linkedBy, ",")}}})
	}
	comps = append(comps, obj{"type": "library", "bom-ref": "pkg:golang/stdlib@" + r.Go, "name": "stdlib", "version": r.Go, "purl": "pkg:golang/stdlib@" + r.Go,
		"scope": "required", "supplier": obj{"name": "golang.org"}, "licenses": []obj{{"license": obj{"id": "BSD-3-Clause"}}}})
	keys := make([]string, 0, len(deps))
	for k := range deps {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	depList := make([]obj, 0, len(keys))
	for _, k := range keys {
		depList = append(depList, obj{"ref": k, "dependsOn": deps[k]})
	}
	doc := obj{
		"$schema": "http://cyclonedx.org/schema/bom-1.6.schema.json", "bomFormat": "CycloneDX", "specVersion": "1.6",
		"serialNumber": "urn:uuid:" + uuidOf("cdx", r.Version, r.Archives[r.Platforms[0]]), "version": 1,
		"metadata": obj{
			"timestamp": r.Created, "lifecycles": []obj{{"phase": "build"}},
			"tools":   obj{"components": []obj{{"type": "application", "name": product + " tools/release/sbom", "version": r.Version}}},
			"authors": []obj{{"name": "Versatile"}}, "supplier": obj{"name": "Versatile", "url": []string{"https://versatile.sh"}},
			"component": obj{"type": "application", "bom-ref": product, "name": product, "version": r.Version, "supplier": obj{"name": "Versatile"},
				"licenses": []obj{{"license": obj{"id": "MIT"}}}, "purl": "pkg:github/versatile-sh/" + product + "@" + r.Version},
			"properties": []obj{{"name": product + ":supplier-derivation", "value": supplierNote}},
		},
		"components": comps, "dependencies": depList,
	}
	return marshal(doc)
}
