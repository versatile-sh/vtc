package impact

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// Map is a learned record of which tests cover which functions.
type Map struct {
	// GoVersion is the go env GOVERSION of the learn that wrote the map.
	GoVersion string
	// Key is the caller key stored with the map.
	Key string
	// Files is the digest snapshot stored with the map.
	Files map[string]string
	skel  map[string]string
	pkgs  map[string]*pkgState
	ok    bool
}

// Pick is the tests of one package that a change can reach.
// All means every test of the package; an empty Tests list means no changed code is linked into them.
type Pick struct {
	// All means every test of the package can be reached.
	All bool
	// Tests are the sorted names that can be reached when All is false.
	Tests []string
	// Reason explains the pick.
	Reason string
}

type pkgState struct {
	dir    string
	opaque bool
	why    string
	tests  []string
	always []int
	funcs  map[string]funcState
}

type funcState struct {
	hash     string
	tests    []int
	unmapped bool
	empty    bool
}

const learnerVersion = 2

type diskMap struct {
	Learner int                `json:"learner,omitempty"`
	Go      string             `json:"go"`
	Key     string             `json:"key"`
	Files   map[string]string  `json:"files"`
	Skel    map[string]string  `json:"skel,omitempty"`
	Pkgs    map[string]diskPkg `json:"pkgs,omitempty"`
}

type diskPkg struct {
	Dir    string            `json:"dir"`
	Opaque bool              `json:"opaque,omitempty"`
	Tests  []string          `json:"tests,omitempty"`
	Always []int             `json:"always,omitempty"`
	Sets   [][]int           `json:"sets,omitempty"`
	Funcs  map[string]diskFn `json:"funcs,omitempty"`
}

type diskFn struct {
	H string `json:"h"`
	S int    `json:"s,omitempty"`
	U bool   `json:"u,omitempty"`
	E bool   `json:"e,omitempty"`
}

// Valid reports whether the map was learned or loaded for this Go version and caller key, by this version of Learn.
func (m Map) Valid(goVersion, key string) bool {
	return m.ok && m.GoVersion == goVersion && m.Key == key
}

// Save writes the map as compact JSON, replacing path in one rename.
func (m Map) Save(path string) error {
	data, err := json.Marshal(m.disk())
	if err != nil {
		return fmt.Errorf("encode the impact map: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("write the impact map: %w", err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), 0o600), os.Rename(tmp.Name(), path)); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write the impact map: %w", err)
	}
	return nil
}

// Load reads a map written by Save.
// A missing file returns ok false and a nil error.
func Load(path string) (Map, bool, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if os.IsNotExist(err) {
			return Map{}, false, nil
		}
		return Map{}, false, err
	}
	var disk diskMap
	if err := json.Unmarshal(data, &disk); err != nil {
		return Map{}, false, fmt.Errorf("decode the impact map: %w", err)
	}
	m, err := disk.toMap()
	if err != nil {
		return Map{}, false, err
	}
	return m, true, nil
}

func (m Map) disk() diskMap {
	out := diskMap{Learner: learnerVersion, Go: m.GoVersion, Key: m.Key, Files: m.Files, Skel: m.skel, Pkgs: map[string]diskPkg{}}
	if out.Files == nil {
		out.Files = map[string]string{}
	}
	for path, pkg := range m.pkgs {
		out.Pkgs[path] = pkg.disk()
	}
	if len(out.Pkgs) == 0 {
		out.Pkgs = nil
	}
	return out
}

func (p *pkgState) disk() diskPkg {
	sets, index := sharedSets(p.funcs)
	funcs := make(map[string]diskFn, len(p.funcs))
	for id, fn := range p.funcs {
		item := diskFn{H: fn.hash, U: fn.unmapped, E: fn.empty}
		if !fn.unmapped {
			item.S = index[id]
		}
		funcs[id] = item
	}
	if len(funcs) == 0 {
		funcs = nil
		sets = nil
	}
	return diskPkg{Dir: p.dir, Opaque: p.opaque, Tests: p.tests, Always: p.always, Sets: sets, Funcs: funcs}
}

func sharedSets(funcs map[string]funcState) ([][]int, map[string]int) {
	keys := make([]string, 0, len(funcs))
	for id, fn := range funcs {
		if !fn.unmapped {
			keys = append(keys, id)
		}
	}
	slices.Sort(keys)
	var sets [][]int
	lookup := map[string]int{}
	index := map[string]int{}
	for _, id := range keys {
		key := intsKey(funcs[id].tests)
		n, ok := lookup[key]
		if !ok {
			n = len(sets)
			cp := append([]int(nil), funcs[id].tests...)
			sets = append(sets, cp)
			lookup[key] = n
		}
		index[id] = n
	}
	return sets, index
}

func intsKey(idx []int) string {
	b := make([]byte, 0, len(idx)*4)
	for i, n := range idx {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, []byte(fmt.Sprintf("%d", n))...)
	}
	return string(b)
}

func (d diskMap) toMap() (Map, error) {
	if d.Go == "" {
		return Map{}, fmt.Errorf("decode the impact map: empty go version")
	}
	m := Map{GoVersion: d.Go, Key: d.Key, Files: d.Files, skel: d.Skel, pkgs: map[string]*pkgState{}, ok: d.Learner == learnerVersion}
	if m.Files == nil {
		m.Files = map[string]string{}
	}
	if m.skel == nil {
		m.skel = map[string]string{}
	}
	for path, pkg := range d.Pkgs {
		st, err := pkg.toState()
		if err != nil {
			return Map{}, fmt.Errorf("decode the impact map of %s: %w", path, err)
		}
		m.pkgs[path] = st
	}
	return m, nil
}

func (d diskPkg) toState() (*pkgState, error) {
	for _, n := range d.Always {
		if n < 0 || n >= len(d.Tests) {
			return nil, fmt.Errorf("always index %d", n)
		}
	}
	funcs := make(map[string]funcState, len(d.Funcs))
	for id, fn := range d.Funcs {
		st := funcState{hash: fn.H, unmapped: fn.U, empty: fn.E}
		if !fn.U {
			if fn.S < 0 || fn.S >= len(d.Sets) {
				return nil, fmt.Errorf("function %s set %d", id, fn.S)
			}
			for _, n := range d.Sets[fn.S] {
				if n < 0 || n >= len(d.Tests) {
					return nil, fmt.Errorf("function %s test %d", id, n)
				}
			}
			st.tests = append([]int(nil), d.Sets[fn.S]...)
		}
		funcs[id] = st
	}
	dir := d.Dir
	if dir == "" {
		dir = "."
	}
	return &pkgState{dir: dir, opaque: d.Opaque, tests: append([]string(nil), d.Tests...), always: append([]int(nil), d.Always...), funcs: funcs}, nil
}
