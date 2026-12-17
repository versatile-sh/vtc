package jest

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"
)

var errOrphan = errors.New("a snapshot file belongs to no test file")

// OrphanSnapshot reports whether a snapshot file under the project's roots belongs to no test file, which fails a Jest
// run; a root that cannot be read counts as one.
func (p Project) OrphanSnapshot() bool {
	for _, root := range p.Roots {
		err := filepath.WalkDir(root, func(f string, d iofs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && f != root && (d.Name() == "node_modules" || d.Name() == ".git"):
				return filepath.SkipDir
			case d.IsDir() || filepath.Base(filepath.Dir(f)) != "__snapshots__":
				return nil
			}
			test, ok := strings.CutSuffix(d.Name(), ".snap")
			if !ok {
				return nil
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(filepath.Dir(f)), test)); err != nil {
				return errOrphan
			}
			return nil
		})
		if err != nil {
			return true
		}
	}
	return false
}
