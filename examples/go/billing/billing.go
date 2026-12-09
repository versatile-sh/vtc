// Package billing totals invoices; its tests are the medium ones, about one second each.
package billing

// Total returns the sum of the line amounts in cents minus discount, never below zero.
func Total(lines []int, discount int) int {
	sum := 0
	for _, line := range lines {
		sum += line
	}
	return max(sum-discount, 0)
}
