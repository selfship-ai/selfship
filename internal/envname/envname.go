// Package envname reads Selfship environment variables. Before the rename
// they were spelled APTSY_*, so each SELFSHIP_* name falls back to that one.
package envname

import "os"

// Get returns SELFSHIP_<suffix>, or APTSY_<suffix> when that is unset or empty.
func Get(suffix string) string {
	if v := os.Getenv("SELFSHIP_" + suffix); v != "" {
		return v
	}
	return os.Getenv("APTSY_" + suffix)
}

// Or returns Get(suffix), or fallback when both names are unset or empty.
func Or(suffix, fallback string) string {
	if v := Get(suffix); v != "" {
		return v
	}
	return fallback
}
