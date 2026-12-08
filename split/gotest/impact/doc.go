// Package impact learns which top-level tests reach which functions and which of those tests a later change can affect.
// When the learned map cannot prove a test is unaffected, the package's tests are all selected.
package impact
