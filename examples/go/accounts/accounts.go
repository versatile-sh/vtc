// Package accounts opens and freezes accounts; its TestMain is slow, so vtc never cuts it.
package accounts

// Account is a customer account that can be frozen.
type Account struct {
	frozen bool
}

// Freeze stops the account from taking new entries.
func (a *Account) Freeze() {
	a.frozen = true
}

// Frozen reports whether the account takes no new entries.
func (a *Account) Frozen() bool {
	return a.frozen
}
