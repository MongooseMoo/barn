package vm

import (
	"strings"
	"testing"
)

// Indexing a WAIF calls its class's :_index or :_set_index, so a task can be
// suspended inside an index read, inside the read of a nested assignment's
// collection, or inside a store. Toast pauses each at the instruction after the
// index opcode (execute.cc OP_REF, OP_PUSH_REF, OP_INDEXSET) and holds the value
// an assignment stores as the activation's temporary. ExportNativeSnapshot
// refused them all ("instruction position N is not paused at a call"). Each
// case must end the same with every suspension checkpointed through Toast's
// form.
func TestCheckpointExportsWaifIndexCalls(t *testing.T) {
	const world = `c = create(#-1);
add_property(c, ":d", 0, {#0, "rw"});
add_verb(c, {#0, "rxd", "new"}, {"this", "none", "this"});
set_verb_code(c, "new", {"w = new_waif();", "w.d = args[1];", "return w;"});
add_verb(c, {#0, "rxd", ":_index"}, {"this", "none", "this"});
set_verb_code(c, ":_index", {"suspend(0);", "return this.d[args[1]];"});
add_verb(c, {#0, "rxd", ":_set_index"}, {"this", "none", "this"});
set_verb_code(c, ":_set_index", {"{i, v} = args;", "args = {};", "suspend(0);", "t = this.d;", "t[i] = v;", "this.d = t;", "return this;"});
w = c:new({1, 2, {3, 4}});
n = c:new({5, w});
`
	for _, source := range []string{
		"return {7, w[2], 8};",
		"return w[2] + w[1];",
		"return w[w[1]];",
		"x = (w[2] = 9);\nreturn {x, w.d};",
		"return {1, w[2] = {9, 8}, w.d};",
		"w[1] = w[2] = 6;\nreturn w.d;",
		"w[w[1]] = w[2] + 1;\nreturn w.d;",
		"x = (w[3][2] = 9);\nreturn {x, w.d};",
		"x = (w[3][1..2] = {8, 9, 10});\nreturn {x, w.d};",
		"x = (n[2][1] = 9);\nreturn {x, n.d[1], w.d};",
		"x = (n[2][3][$] = 9);\nreturn {x, n.d[1], w.d};",
		"l = {1, {w}};\nx = (l[2][1][2] = 9);\nreturn {x, l[1], l[2][1] == w, w.d};",
		"m = [\"a\" -> w];\nm[\"a\"][3][1] = \"s\";\nreturn {m[\"a\"] == w, w.d};",
		"o = #0;\nadd_property(o, \"q\", w, {#0, \"rw\"});\nx = (o.q[1] = 9);\nr = {x, o.q == w, w.d, o.q[1]};\ndelete_property(o, \"q\");\nreturn r;",
		"add_property(#0, \"q\", w, {#0, \"rw\"});\n#0.(\"q\")[3][2] = 9;\nr = {#0.q == w, w.d};\ndelete_property(#0, \"q\");\nreturn r;",
		"n.d = w;\nx = (n.d[1] = 9);\nreturn {x, n.d == w, w.d};",
		"w[{w = n, 1}[2]] = 9;\nreturn {w == n, w.d[1], n.d[1]};",
		"try\n  w[9] = 1;\nexcept e (E_RANGE)\n  return {e[1], n.d[1]};\nendtry",
		"return `w[9] ! E_RANGE => 4';",
		"r = {};\nfor i in ({1, 2})\n  w[i] = i * 10;\n  r = {@r, w[i]};\nendfor\nreturn r;",
		"try\n  w[1] = 7;\nfinally\n  w[2] = 8;\nendtry\nreturn w.d;",
		"fork (0)\n  w[1] = w[2];\nendfork\nsuspend(0);\nreturn 1;",
	} {
		t.Run(strings.ReplaceAll(source, "\n", " "), func(t *testing.T) {
			difference, skip := checkpointResumeDifference(t, world+source, checkpointSuspendedVM, sourceFuzzTicks, true)
			if difference != "" || skip != "" {
				t.Fatalf("difference %q, skip %q; want neither\nsource:\n%s", difference, skip, source)
			}
		})
	}
}
