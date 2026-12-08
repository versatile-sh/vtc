// Package ledger keeps a running balance; its tests are the long ones, two to five seconds each.
package ledger

// Balance returns the balance after applying every entry in cents, in order.
func Balance(entries []int) int {
	sum := 0
	for _, entry := range entries {
		sum += entry
	}
	return sum
}
