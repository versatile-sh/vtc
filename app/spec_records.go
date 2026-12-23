package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func specRecordDir(env Env, arg string) string {
	dir := env.pwPath(arg)
	if filepath.Base(dir) == specRecordFile {
		return filepath.Dir(dir)
	}
	return dir
}

func foldersWith(env Env, arg string, files ...string) []string {
	dirs := []string{arg}
	inside, _ := os.ReadDir(env.pwPath(arg))
	for _, e := range inside {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(arg, e.Name()))
		}
	}
	return slices.DeleteFunc(dirs, func(dir string) bool {
		return !slices.ContainsFunc(files, func(name string) bool {
			_, err := os.Stat(filepath.Join(specRecordDir(env, dir), name))
			return err == nil
		})
	})
}

func shardFolders(env Env, arg, file string) []string {
	if dirs := foldersWith(env, arg, file, specProgress, specLogFile); len(dirs) > 0 {
		return dirs
	}
	return []string{arg}
}

func specRecords(env Env, arg string) []spec.ShardInput {
	dirs := shardFolders(env, arg, specRecordFile)
	inputs := make([]spec.ShardInput, len(dirs))
	for i, dir := range dirs {
		inputs[i] = readSpecRecord(env, dir)
		if dir == arg && len(dirs) > 1 {
			inputs[i].Name = filepath.Join(arg, specRecordFile)
		}
	}
	return inputs
}

func readSpecRecord(env Env, arg string) spec.ShardInput {
	in, dir := spec.ShardInput{Name: arg}, specRecordDir(env, arg)
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, specRecordFile)))
	if err != nil {
		in.Err = fmt.Errorf("%w (fix: %s)", err, noRecordFix(arg, dir))
		return in
	}
	if in.Record, in.Err = spec.ParseRecord(data); in.Err != nil {
		return in
	}
	in.Results, err = os.ReadFile(filepath.Clean(filepath.Join(dir, specResultsFile)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		in.Err = onDisk(err)
	}
	return in
}

func noRecordFix(arg, dir string) string {
	if _, err := os.Stat(dir); err != nil && strings.ContainsAny(filepath.Base(arg), "*?[") {
		return fmt.Sprintf("give the folder %s and not a pattern: a pattern matches nothing when the only record lies in the folder itself", filepath.Dir(arg))
	}
	return "read the log of its job; the shard stopped before it wrote its record"
}
