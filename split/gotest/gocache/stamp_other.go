//go:build !linux && !darwin

package gocache

import "time"

// Supported reports whether Stamp can see every change to a file on this system.
const Supported = false

// Stamp cannot see every change to a file on this system, so it never succeeds.
func Stamp(string) (stamp string, changed time.Time, ok bool) {
	return "", time.Time{}, false
}
