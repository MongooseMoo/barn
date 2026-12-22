package dbtool

import "testing"

// Toast's is_wizard(progr) reads the programmer's wizard flag at every check
// (db_objects.cc is_wizard), so clearing it takes wizard authority away at
// once: inside the same verb, and in a caller after a callee cleared it.
func TestClearedWizardFlagRemovesAuthorityAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name, program string
	}{
		{"same activation", `#3.wizard = 0; return {` + "`#1.wizard = 1 ! ANY', `#1.programmer = 1 ! ANY'" + `, #1.wizard, #3.wizard};`},
		{"after a callee cleared it", `add_verb(#1, {#3, "rxd", "dewiz"}, {"this", "none", "this"}); set_verb_code(#1, "dewiz", {"#3.wizard = 0;"}); #1:dewiz(); return {` + "`#1.wizard = 1 ! ANY', `#1.programmer = 1 ! ANY'" + `, #1.wizard, #3.wizard};`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := NewMinimalStore()
			if err != nil {
				t.Fatalf("NewMinimalStore: %v", err)
			}
			out, errOut, err := runEval(t, store, tc.program)
			if err != nil {
				t.Fatalf("EvalExpression: %v\nstderr: %s", err, errOut)
			}
			if want := "=> {E_PERM, E_PERM, 0, 0}\n"; out != want {
				t.Fatalf("printed %q, want %q", out, want)
			}
		})
	}
}

// Issue #2409: recycling the programmer gives #-1 the objects it owned (Toast
// bf_recycle runs db_fixup_owners), so the recycled programmer neither is a
// wizard nor owns #0 any more and recycle(#0) raises E_PERM.
func TestRecycledProgrammerLosesOwnership(t *testing.T) {
	store, err := NewMinimalStore()
	if err != nil {
		t.Fatalf("NewMinimalStore: %v", err)
	}
	out, errOut, err := runEval(t, store, "recycle(#3); return {#0.owner, `recycle(#0) ! ANY', valid(#0)};")
	if err != nil {
		t.Fatalf("EvalExpression: %v\nstderr: %s", err, errOut)
	}
	if want := "=> {#-1, E_PERM, 1}\n"; out != want {
		t.Fatalf("printed %q, want %q", out, want)
	}
}
