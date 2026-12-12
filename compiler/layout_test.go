package compiler

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
)

func TestBuiltinLayoutFingerprints(t *testing.T) {
	compiler := New(map[string]int{"Zebra": 0, "aardvark": 2, "alias": 2, "buffalo": 7})
	want := sha256.Sum256([]byte("AARDVARK:2\nALIAS:2\nBUFFALO:7\nZEBRA:0\n"))
	if compiler.layout != want {
		t.Errorf("full layout = %x, want %x", compiler.layout, want)
	}
	for _, older := range []string{"ZEBRA:0\n", "AARDVARK:2\nALIAS:2\nZEBRA:0\n"} {
		if !compiler.Accepts(&bytecode.Program{BuiltinLayout: sha256.Sum256([]byte(older))}) {
			t.Errorf("compiler rejected earlier layout %q", older)
		}
	}
	if compiler.Accepts(&bytecode.Program{BuiltinLayout: sha256.Sum256([]byte("AARDVARK:2\nZEBRA:0\n"))}) {
		t.Error("compiler accepted a layout that omits an alias within an ID group")
	}
}

func BenchmarkCompilerNewBuiltinLayout(b *testing.B) {
	builtins := make(map[string]int, 256)
	for id := range 256 {
		builtins[fmt.Sprintf("builtin_%03d", 255-id)] = id
	}
	b.ReportAllocs()
	for b.Loop() {
		New(builtins)
	}
}

func TestForkSourcePreservesElseIfArms(t *testing.T) {
	source := []string{
		"fork (0)",
		"  if (1)",
		"    return 1;",
		"  elseif (2)",
		"    return 2;",
		"  else",
		"    if (3)",
		"      return 3;",
		"    endif",
		"  endif",
		"endfork",
	}
	compiler := New(nil)
	ordinary, diagnostics := compiler.CompileMOO(source)
	if len(diagnostics) != 0 {
		t.Fatalf("compile fork: %v", diagnostics)
	}
	native, err := compiler.Rebuild(source, bytecode.Origin{Native: true, NativeVector: -1, LanguageVersion: 17})
	if err != nil {
		t.Fatalf("rebuild native fork: %v", err)
	}
	for name, program := range map[string]*bytecode.Program{"ordinary": ordinary, "native": native} {
		if len(program.ForkSources) != 1 {
			t.Errorf("%s: got %d fork sources, want 1", name, len(program.ForkSources))
			continue
		}
		body := strings.Join(program.ForkSources[0], "\n")
		if !strings.Contains(body, "\nelseif (2)\n") || !strings.Contains(body, "\nelse\nif (3)\n") {
			t.Errorf("%s: fork source lost elseif or nested if: %s", name, body)
		}
	}
	if warmed, diagnostics := compiler.CompileMOO(source); warmed != ordinary || len(diagnostics) != 0 {
		t.Fatal("warm compiler cache lost the fork source")
	}
	source[4] = "    return 200;"
	edited, diagnostics := compiler.CompileMOO(source)
	if edited == nil || edited == ordinary || len(diagnostics) != 0 || len(edited.ForkSources) != 1 ||
		!strings.Contains(strings.Join(edited.ForkSources[0], "\n"), "\nreturn 200;\n") {
		t.Fatalf("editing fork source served stale bytecode: %v", diagnostics)
	}
}
