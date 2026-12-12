package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// The sqlite wrapper shape of internal/fuzzseed sqliteWrap: every return is
// {"return", value, sqllog}, a caught error {"raise", code, sqllog}.
const sqliteShape = `sqllog = {};
try
  return {"return", function_info(), sqllog};
except sqle (ANY)
  return {"raise", sqle[1], sqllog};
endtry
return {"return", 0, sqllog};`

func TestValueProducer(t *testing.T) {
	cases := []struct {
		name, source, toast, barn, want string
	}{
		// Run 48941805156 F02897: the whole returned value is function_info()'s.
		{"bare builtin", "return function_info();",
			`{{"run_gc", 0, 0, {}}}`, `{{"abs", 1, 1, {-2}}, {"acos", 1, 1, {9}}}`, "function_info()"},
		// F02688: the differing element of the wrapper's list is function_info()'s;
		// the {"return", 0, sqllog} return is a literal 0 there, so it cannot
		// have produced either value.
		{"sqlite return", sqliteShape,
			`{"return", {{"run_gc", 0, 0, {}}}, {}}`, `{"return", {{"abs", 1, 1, {-2}}}, {}}`, "function_info()"},
		// F05167: only the raise arm's list starts with "raise".
		{"sqlite raise", sqliteShape, `{"raise", E_FLOAT, {}}`, `{"raise", E_TYPE, {}}`, "index"},
		// F06979: sqllog holds SELECT 1.5, 0.1 + 0.2, 1e300 * 1e10's row, and
		// both engines spell the infinity inf.0 (internal/floattext), which is
		// not MOO syntax.
		{"non-finite floats", sqliteShape,
			`{"return", {{"run_gc", 0, 0, {}}}, {E_TYPE, {{{1.5, 0.3, inf.0, -inf.0, nan.0, -nan.0, "inf.0"}}}}}`,
			`{"return", {{"abs", 1, 1, {-2}}}, {E_TYPE, {{{1.5, 0.3, inf.0, -inf.0, nan.0, -nan.0, "inf.0"}}}}}`,
			"function_info()"},
		{"non-finite floats differ", "return {1, sqrt(f)};", "{1, nan.0}", "{1, -nan.0}", "sqrt()"},
		// F05098.
		{"callers", "return callers();",
			`{{#-1, "eval", #-1, #-1, #3}}`, `{{#-1, "eval", #-1, #-1, #3}, {#-1, "", #3, #-1, #3}}`, "callers()"},
		{"index of a builtin", "return {1, v, callers()[1][2]};", `{1, 2, "a"}`, `{1, 2, "b"}`, "index of callers()"},
		{"operator", "n = 3; return 1 + n;", "4", "5", "add"},
		{"verb call", "return #0:foo();", "1", "2", "verb call"},
		{"negated literal is a value", "return {-1, abs(n)};", "{-1, 1}", "{-1, 2}", "abs()"},
		{"map literal value", `return ["a" -> 1, "b" -> length(s)];`, `["a" -> 1, "b" -> 2]`, `["a" -> 1, "b" -> 3]`, "map"},
		// A return inside a fork body ends the forked task, not the program.
		{"fork body ignored", `fork (0) return length("a"); endfork return abs(-1);`, "1", "2", "abs()"},
		// Both returns could have produced both values.
		{"two producers", "if (n) return length(l); endif return abs(n);", "1", "2", "unattributed"},
		// No return could have produced both values: the engines took
		// different paths.
		{"literal return", "return 2;", "1", "2", "unattributed"},
		// An unprintable value cannot rule a return out or find the
		// differing element, so the producer is the whole return's.
		{"unparseable value", "return create(#1, 1);", "*anonymous*", "*anonymous*x", "create()"},
		{"lists of different length", "return {1, @l};", "{1, 2}", "{1, 2, 3}", "list"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := valueProducer(c.source, c.toast, c.barn)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("valueProducer = %q, want %q", got, c.want)
			}
		})
	}
}

func TestValueProducerUnparseableSource(t *testing.T) {
	got, err := valueProducer("return f(;", "1", "2")
	if err == nil || got != unattributed {
		t.Fatalf("valueProducer = %q, %v; want %q and a parse error", got, err, unattributed)
	}
}

func TestAttributeValues(t *testing.T) {
	lines := []string{
		`{"source": "return function_info();", "toast": "{1}", "barn": "{2}"}`,
		`{"source": "return f(;", "toast": "1", "barn": "2"}`,
	}
	var out bytes.Buffer
	if err := attributeValues(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(got) != 2 || got[0] != `{"producer":"function_info()"}` {
		t.Fatalf("attributeValues printed %q", out.String())
	}
	var second producerRecord
	if err := json.Unmarshal([]byte(got[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second.Producer != unattributed || second.Error == "" {
		t.Errorf("line 2 = %s, want unattributed with a parse error", got[1])
	}
}
