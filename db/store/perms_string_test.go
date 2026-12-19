package store

import "testing"

// TestPermsStringEveryCombination checks the permission-string tables against
// the letters each bit stands for, in Toast's order.
func TestPermsStringEveryCombination(t *testing.T) {
	for p := PropertyPerms(0); p < 16; p++ {
		want := ""
		for _, bit := range []struct {
			perm   PropertyPerms
			letter string
		}{{PropRead, "r"}, {PropWrite, "w"}, {PropChown, "c"}} {
			if p.Has(bit.perm) {
				want += bit.letter
			}
		}
		if got := p.String(); got != want {
			t.Errorf("PropertyPerms(%d).String() = %q, want %q", p, got, want)
		}
	}
	for p := VerbPerms(0); p < 32; p++ {
		want := ""
		for _, bit := range []struct {
			perm   VerbPerms
			letter string
		}{{VerbRead, "r"}, {VerbWrite, "w"}, {VerbExecute, "x"}, {VerbDebug, "d"}} {
			if p.Has(bit.perm) {
				want += bit.letter
			}
		}
		if got := p.String(); got != want {
			t.Errorf("VerbPerms(%d).String() = %q, want %q", p, got, want)
		}
	}
}
