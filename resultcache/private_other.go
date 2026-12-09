//go:build !windows

package resultcache

func private(string) error {
	return nil
}
