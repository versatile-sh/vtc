package gotest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

type oracleIndexed struct {
	Name, Dir string
	Files     []string
}

type oracleGraph struct {
	Indexed map[string]oracleIndexed
	Roots   map[string][]string
}

func oracleOf(root string, pkgs []listedPackage) oracleGraph {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	v := oracleGraph{Indexed: map[string]oracleIndexed{}, Roots: map[string][]string{}}
	for _, p := range pkgs {
		if p.Standard || p.Dir == "" || p.ForTest != "" || strings.Contains(p.ImportPath, " ") || (p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test")) {
			continue
		}
		dir, ok := relative(realRoot, p.Dir)
		if !ok {
			continue
		}
		files := slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles,
			p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles)
		for _, f := range p.TestGoFiles {
			files = append(files, "test:"+f)
		}
		for _, f := range p.XTestGoFiles {
			files = append(files, "xtest:"+f)
		}
		slices.Sort(files)
		v.Indexed[p.ImportPath] = oracleIndexed{Name: p.Name, Dir: dir, Files: files}
	}
	reach := map[string]map[string]bool{}
	for _, p := range pkgs {
		if p.Standard || p.DepOnly {
			continue
		}
		r := rootOf(p)
		if reach[r] == nil {
			reach[r] = map[string]bool{}
		}
		for _, d := range append([]string{p.ImportPath}, p.Deps...) {
			if _, ok := v.Indexed[bare(d)]; ok {
				reach[r][bare(d)] = true
			}
		}
	}
	for r, set := range reach {
		var list []string
		for d := range set {
			list = append(list, d)
		}
		slices.Sort(list)
		v.Roots[r] = list
	}
	return v
}

func (g *Go) oracle(ctx context.Context, root, dir string, patterns []string, native []listedPackage, why string) {
	if why != "" {
		fmt.Fprintf(os.Stderr, "vtc graph: go list (%s)\n", why)
		return
	}
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list", "-deps", "-test", AffectedJSON}, orAll(patterns)...)...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vtc graph: native, go list failed: %v\n", err)
		panic("vtc graph oracle: go list failed where the native graph answered")
	}
	listed, err := decodeList(out)
	if err != nil {
		panic("vtc graph oracle: go list output unreadable")
	}
	got, want := oracleOf(root, native), oracleOf(root, listed)
	if reflect.DeepEqual(got, want) {
		fmt.Fprintf(os.Stderr, "vtc graph: native SAME (%d packages, %d roots)\n", len(got.Indexed), len(got.Roots))
		return
	}
	n := 0
	for k, w := range want.Indexed {
		if gv := got.Indexed[k]; !reflect.DeepEqual(gv, w) && n < 8 {
			fmt.Fprintf(os.Stderr, "vtc graph DIFF package %s: native %+v, go list %+v\n", k, gv, w)
			n++
		}
	}
	for k, gv := range got.Indexed {
		if _, ok := want.Indexed[k]; !ok && n < 8 {
			fmt.Fprintf(os.Stderr, "vtc graph DIFF package %s: native only %+v\n", k, gv)
			n++
		}
	}
	for k, w := range want.Roots {
		if gv := got.Roots[k]; !slices.Equal(gv, w) && n < 16 {
			fmt.Fprintf(os.Stderr, "vtc graph DIFF root %s: native %v, go list %v\n", k, gv, w)
			n++
		}
	}
	for k := range got.Roots {
		if _, ok := want.Roots[k]; !ok && n < 16 {
			fmt.Fprintf(os.Stderr, "vtc graph DIFF root %s: native only\n", k)
			n++
		}
	}
	panic("vtc graph oracle: the native graph differs from go list")
}
