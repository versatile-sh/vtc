package ci

import (
	"fmt"
	"slices"
)

// ModuleDirs maps each package of the plan to the module directory it runs in, relative to the step's directory;
// a plan without modules maps nothing, and every package runs in the step's directory.
func (p Plan) ModuleDirs() map[string]string {
	out := map[string]string{}
	for _, m := range p.Modules {
		for _, pkg := range m.Packages {
			out[pkg] = m.Dir
		}
	}
	return out
}

func (p Plan) checkModules() error {
	if len(p.Modules) == 0 {
		return nil
	}
	dirs := map[string]string{}
	for _, m := range p.Modules {
		for _, pkg := range m.Packages {
			if other, dup := dirs[pkg]; dup {
				return fmt.Errorf("%w: package %q is listed in modules %q and %q", ErrInvalid, pkg, other, m.Dir)
			}
			dirs[pkg] = m.Dir
		}
	}
	for _, pkg := range p.Listing.Packages {
		if _, ok := dirs[pkg]; !ok {
			return fmt.Errorf("%w: package %q is in the listing but in no module", ErrInvalid, pkg)
		}
	}
	for pkg, dir := range dirs {
		if !slices.Contains(p.Listing.Packages, pkg) {
			return fmt.Errorf("%w: package %q of module %q is not in the listing", ErrInvalid, pkg, dir)
		}
	}
	return nil
}
