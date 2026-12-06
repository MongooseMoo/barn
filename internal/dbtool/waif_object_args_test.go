package dbtool

import "testing"

// Toast's object builtins admit a waif as an object (Var::is_object() covers
// OBJ, ANON and WAIF) and then find it invalid: is_valid reads the waif pointer
// as an object number no database reaches. So each raises its invalid-object
// error, not E_TYPE; isa tests the waif's class (objects.cc bf_isa). The
// expected list is what the stock and Mongoose Toast oracles return for this
// input on Test.db.
func TestWaifObjectArgumentsAreInvalidObjects(t *testing.T) {
	probe := `c = create(#-1); add_verb(c, {player, "xd", "new"}, {"this", "none", "this"}); set_verb_code(c, "new", {"return new_waif();"}); w = c:new(); ` +
		`return {` +
		"`respond_to(w, \"x\") ! ANY', `verbs(w) ! ANY', `verb_info(w, \"x\") ! ANY', `verb_args(w, \"x\") ! ANY', `verb_code(w, \"x\") ! ANY', " +
		"`ancestors(w) ! ANY', `descendants(w) ! ANY', `isa(w, c) ! ANY', `object_bytes(w) ! ANY', `chparent(w, c) ! ANY', " +
		"`disassemble(w, \"x\") ! ANY', `recycle(w) ! ANY', `valid(w) ! ANY'};"
	out, errOut, err := runEval(t, evalStore(t), probe)
	if err != nil {
		t.Fatalf("eval: %v\nstderr: %s", err, errOut)
	}
	const want = "=> {E_INVARG, E_INVARG, E_INVARG, E_TYPE, E_INVARG, E_INVARG, E_INVARG, 1, E_INVIND, E_INVARG, E_INVARG, E_INVARG, 0}\n"
	if out != want {
		t.Fatalf("got  %s want %s", out, want)
	}
}
