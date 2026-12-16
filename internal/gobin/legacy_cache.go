package gobin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	legacyMark = "legacy-migrated"
	legacyRoot = "shinsoku"
)

// LegacyFolders are the folders vtc kept under <userCache>/shinsoku before the rename; its runner keeps results there.
var LegacyFolders = []string{"githashes", "goenv", "golist", "jsgraph"}

// MigrateLegacy moves, for this release only, the folders vtc kept under <userCache>/shinsoku into <userCache>/vtc once.
// An entry already there wins and shinsoku/results stays; it reports whether anything moved.
func MigrateLegacy(userCache string) bool {
	if userCache == "" {
		return false
	}
	mark := filepath.Join(userCache, "vtc", legacyMark)
	if _, err := os.Lstat(mark); err == nil {
		return false
	}
	moved := false
	for _, name := range LegacyFolders {
		src := filepath.Join(userCache, legacyRoot, name)
		if _, err := os.Lstat(src); err == nil {
			moved = true
		}
		if moveFolder(src, filepath.Join(userCache, "vtc", name)) != nil {
			return false
		}
	}
	if err := os.MkdirAll(filepath.Dir(mark), 0o750); err == nil {
		_ = os.WriteFile(mark, nil, 0o600)
	}
	return moved
}

func moveFolder(src, dst string) error {
	if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		return os.Rename(src, dst)
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		to := filepath.Join(dst, e.Name())
		if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) {
			if err := os.Rename(filepath.Join(src, e.Name()), to); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(src)
}

func legacyKey(r Request, p plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s", r.Dir, strings.Join(buildFlags(r, p), "\x00"), goflags(r))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func adopt(r Request, p plan, store string) {
	for _, root := range LegacyRoots(r.UserCache) {
		old := filepath.Join(root, legacyKey(r, p))
		if _, err := os.Lstat(old); err != nil {
			continue
		}
		if _, err := os.Lstat(store); err == nil || os.MkdirAll(filepath.Dir(store), 0o750) != nil {
			return
		}
		if os.Rename(old, store) == nil {
			return
		}
		tmp, err := os.MkdirTemp(filepath.Dir(store), ".adopt-")
		if err != nil {
			return
		}
		if copyStore(old, tmp) == nil && os.Rename(tmp, store) == nil {
			_ = os.RemoveAll(old)
			return
		}
		_ = os.RemoveAll(tmp)
	}
}

// clearIdle removes the stores of root not used for an hour, then root itself when nothing is left.
func clearIdle(root string, now time.Time) Freed {
	var freed Freed
	ents, err := os.ReadDir(root)
	if err != nil {
		return freed
	}
	for _, e := range ents {
		if !e.IsDir() || !isKey(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if now.Sub(readUsed(dir)) < inUseGrace {
			continue
		}
		n := readSize(dir)
		if os.RemoveAll(dir) == nil {
			freed.Stores++
			freed.Bytes += n
		}
	}
	_ = os.Remove(root)
	return freed
}

func copyStore(from, to string) error {
	ents, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o750); err != nil {
		return err
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		if err := copyFile(filepath.Clean(filepath.Join(from, e.Name())), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to string) (err error) {
	in, err := os.Open(filepath.Clean(from))
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Clean(to), os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

func migrateLegacy(r Request, p plan) {
	if r.UserCache == "" {
		return
	}
	moved := MigrateLegacy(r.UserCache)
	adopt(r, p, filepath.Join(r.Cache, key(r, p)))
	for _, root := range LegacyRoots(r.UserCache) {
		if clearIdle(root, r.Now()).Stores > 0 {
			moved = true
		}
	}
	if moved {
		fmt.Fprintln(r.Stderr, "vtc: moved or deleted the test binaries and caches kept under the old shinsoku name and in the user cache; this migration exists in this release only and is removed in the next")
	}
}

// LegacyRoots returns the user-cache folders earlier versions kept test binaries in.
func LegacyRoots(userCache string) []string {
	return []string{filepath.Join(userCache, "vtc", "testbin"), filepath.Join(userCache, legacyRoot, "testbin")}
}
