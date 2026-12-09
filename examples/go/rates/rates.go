// Package rates converts amounts between currencies; its test holds many tiny subtests.
package rates

// Convert returns amount in cents multiplied by rate in basis points, rounded down.
func Convert(amount, rate int) int {
	return amount * rate / 10000
}
