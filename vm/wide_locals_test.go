package vm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// wideLocalsSource is a verb with 300 named variables, so every local
// operand is a uint16 behind OP_WIDE_LOCALS, that uses each instruction the
// prefix widens: assignment and reads, indexed and range assignment, `$`,
// collection, keyed and range loops, scatter, a catch with and without a
// default, computed except codes and a map literal.
// suspend, when set, is placed inside the loops.
func wideLocalsSource(suspend string) string {
	var b strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&b, "v%d = %d;\n", i, i)
	}
	b.WriteString(`l = {1, 2, 3};
l[2] = 20;
l[1..1] = {10};
m = ["a" -> 1];
m["b"] = 2;
s = 0;
for x in (l) ` + suspend + ` s = s + x; endfor
for x, k in (l) s = s + k; endfor
for r in [1..3] ` + suspend + ` s = s + r; endfor
{p, ?q = 7, @rest} = {100, 200, 300};
e = ` + "`l[9] ! E_RANGE'" + `;
d = ` + "`l[9] ! E_RANGE => -1'" + `;
c = {E_RANGE};
try l[9]; except (@c) s = s + 1000; endtry
return {v1, v300, l, l[$], m, s, p, q, rest, e, d};
`)
	return b.String()
}

const wideLocalsResult = `{1, 300, {10, 20, 3}, 3, ["a" -> 1, "b" -> 2], 1045, 100, 200, {300}, E_RANGE, -1}`

func TestWideLocalsProgramRuns(t *testing.T) {
	source := wideLocalsSource("")
	registry := BuildVMRegistry()
	program, diagnostics := registry.Compiler().CompileMOO(strings.Split(source, "\n"))
	if len(diagnostics) != 0 {
		t.Fatalf("compile failed: %v", diagnostics)
	}
	if err := bytecode.VerifyProgram(program); err != nil {
		t.Fatalf("invalid bytecode: %v", err)
	}
	if len(program.VarNames) <= 256 || !strings.Contains(string(program.Code), string([]byte{byte(bytecode.OP_WIDE_LOCALS)})) {
		t.Fatalf("%d names; want a wide-locals program", len(program.VarNames))
	}
	result := runCompiledBytecodeProgram(program, registry, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != wideLocalsResult {
		t.Fatalf("result = %+v (%s), want %s", result, result.Val, wideLocalsResult)
	}
}

// A task suspended inside a wide-locals program is checkpointed, rebuilt from
// its source and finishes as it would have uninterrupted.
func TestWideLocalsProgramSurvivesCheckpoint(t *testing.T) {
	difference, skip := checkpointResumeDifference(t, wideLocalsSource("suspend(0);"), checkpointSuspendedVMInBarnForm, 100000, false)
	if skip != "" || difference != "" {
		t.Fatalf("difference %q, skip %q; want neither", difference, skip)
	}
}

// The first temporary of a wide-locals program sits in the top slot; a catch
// without a default names it one-based (TRY_EXCEPT_LOCAL_WIDE), which must
// still fit its uint16 operand.
func TestWideLocalsCatchIntoTopSlot(t *testing.T) {
	source := "x = {};" + strings.Repeat(" y = `x[1] ! E_RANGE';", 300) + " return y;"
	result := runBytecodeProgram(t, source, nil, nil)
	if result.Flow != types.FlowReturn || result.Val.String() != "E_RANGE" {
		t.Fatalf("result = %+v, want E_RANGE", result)
	}
}
