//go:build !windows && cgo

package builtins

import (
	"fmt"
	"testing"
)

func TestConcurrentCryptDESPlatformMatchesSerial(t *testing.T) {
	for i, salt := range []string{"aa", "bb", "cc", "dd", "ee", "ff", "gg", "hh"} {
		phrase := fmt.Sprintf("case-%d", i)
		want, err := cryptDESPlatform(phrase, salt)
		if err != nil {
			t.Fatalf("serial fixture %d: %v", i, err)
		}
		if len(want) != 13 || want[:2] != salt {
			t.Fatalf("serial fixture %d returned an invalid DES hash: %q", i, want)
		}
		t.Run(salt, func(t *testing.T) {
			t.Parallel()
			for range 8 {
				got, err := cryptDESPlatform(phrase, salt)
				if err != nil || got != want {
					t.Fatalf("concurrent call = %q, %v, want %q", got, err, want)
				}
			}
		})
	}
}
