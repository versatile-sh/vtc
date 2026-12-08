package gocache

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const modTimeCutoff = 2 * time.Second

var (
	errBadTestInputs = errors.New("the list of what the tests read is malformed")
	errFileTooNew    = errors.New("a file the tests read changed in the last 2 seconds")
)

func (c Cache) inputsID(testlog []byte, p Package, env Env, now time.Time) (id, error) {
	testlog = bytes.TrimPrefix(testlog, testlogMagic)
	h := c.newHash()
	godebug, err := c.hashGetenv(env, "GODEBUG")
	if err != nil {
		return id{}, err
	}
	fmt.Fprintf(h, "env GODEBUG %x\n", godebug)
	pwd := p.Dir
	for _, line := range bytes.Split(testlog, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		op, name, found := strings.Cut(string(line), " ")
		if !found {
			return id{}, errBadTestInputs
		}
		switch op {
		default:
			return id{}, errBadTestInputs
		case "getenv":
			v, err := c.hashGetenv(env, name)
			if err != nil {
				return id{}, err
			}
			fmt.Fprintf(h, "env %s %x\n", name, v)
		case "chdir":
			pwd = name
			fmt.Fprintf(h, "chdir %s %x\n", name, c.hashStat(name))
		case "stat":
			if !filepath.IsAbs(name) {
				name = filepath.Join(pwd, name)
			}
			if !inDir(name, p.Root) {
				continue
			}
			fmt.Fprintf(h, "stat %s %x\n", name, c.hashStat(name))
		case "open":
			if !filepath.IsAbs(name) {
				name = filepath.Join(pwd, name)
			}
			if !inDir(name, p.Root) {
				continue
			}
			fh, err := c.hashOpen(name, now)
			if err != nil {
				return id{}, err
			}
			fmt.Fprintf(h, "open %s %x\n", name, fh)
		}
	}
	return sum(h), nil
}

func (c Cache) hashGetenv(env Env, name string) (id, error) {
	if slices.Contains(env.Volatile, name) {
		return id{}, fmt.Errorf("the tests read %s, which changes on every run", name)
	}
	h := c.newHash()
	v, ok := env.Lookup(name)
	if !ok {
		h.Write([]byte{0})
	} else {
		h.Write([]byte{1})
		h.Write([]byte(v))
	}
	return sum(h), nil
}

func (c Cache) hashOpen(name string, now time.Time) (id, error) {
	h := c.newHash()
	info, err := os.Stat(name)
	if err != nil {
		fmt.Fprintf(h, "err %v\n", err)
		return sum(h), nil
	}
	hashWriteStat(h, info)
	if info.IsDir() {
		files, err := os.ReadDir(name)
		if err != nil {
			fmt.Fprintf(h, "err %v\n", err)
		}
		for _, f := range files {
			fmt.Fprintf(h, "file %s ", f.Name())
			finfo, err := f.Info()
			if err != nil {
				fmt.Fprintf(h, "err %v\n", err)
			} else {
				hashWriteStat(h, finfo)
			}
		}
	} else if info.Mode().IsRegular() && now.Sub(info.ModTime()) < modTimeCutoff {
		return id{}, errFileTooNew
	}
	return sum(h), nil
}

func (c Cache) hashStat(name string) id {
	h := c.newHash()
	if info, err := os.Stat(name); err != nil {
		fmt.Fprintf(h, "err %v\n", err)
	} else {
		hashWriteStat(h, info)
	}
	if info, err := os.Lstat(name); err != nil {
		fmt.Fprintf(h, "err %v\n", err)
	} else {
		hashWriteStat(h, info)
	}
	return sum(h)
}

func hashWriteStat(h io.Writer, info fs.FileInfo) {
	fmt.Fprintf(h, "stat %d %x %v %v\n", info.Size(), uint64(info.Mode()), info.ModTime(), info.IsDir())
}

func inDir(path, dir string) bool {
	if dir == "" {
		return false
	}
	if hasFilePathPrefix(path, dir) {
		return true
	}
	xpath, err := filepath.EvalSymlinks(path)
	if err != nil || xpath == path {
		xpath = ""
	} else if hasFilePathPrefix(xpath, dir) {
		return true
	}
	xdir, err := filepath.EvalSymlinks(dir)
	if err == nil && xdir != dir {
		if hasFilePathPrefix(path, xdir) {
			return true
		}
		if xpath != "" && hasFilePathPrefix(xpath, xdir) {
			return true
		}
	}
	return false
}

func hasFilePathPrefix(s, prefix string) bool {
	sv, pv := filepath.VolumeName(s), filepath.VolumeName(prefix)
	s, prefix = s[len(sv):], prefix[len(pv):]
	if sv != pv {
		sv, pv = strings.ToUpper(sv), strings.ToUpper(pv)
	}
	switch {
	default:
		return false
	case sv != pv:
		return false
	case len(s) == len(prefix):
		return s == prefix
	case prefix == "":
		return true
	case len(s) > len(prefix):
		if prefix[len(prefix)-1] == filepath.Separator {
			return strings.HasPrefix(s, prefix)
		}
		return s[len(prefix)] == filepath.Separator && s[:len(prefix)] == prefix
	}
}
