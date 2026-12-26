//go:build !race

package builtins

// raceDetector reports whether the tests run under the race detector, which
// slows Go code, PCRE2 included, several times over.
const raceDetector = false
