// Package catalog holds the product list of the example shop; its tests are the short ones.
package catalog

// Price returns the price in cents of the product with the given code, or 0 when there is none.
func Price(code string) int {
	switch code {
	case "tea":
		return 450
	case "cake":
		return 1200
	case "bread":
		return 700
	}
	return 0
}
