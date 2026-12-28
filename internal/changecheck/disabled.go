//go:build !changecheck

// Package changecheck selects the opt-in build that checks every store's change
// records against its live state. Normal builds compile the checks away.
package changecheck

const Enabled = false
