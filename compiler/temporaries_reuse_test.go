package compiler

import (
	"bytes"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/parser"
)

// repeatedTemporaryConstructs each need a compiler temporary per occurrence.
var repeatedTemporaryConstructs = map[string]string{
	"dollar index":         "y = x[$];",
	"caret index":          "y = x[^];",
	"nested dollar index":  "y = x[$][$];",
	"dollar range":         "y = x[2..$];",
	"collection loop":      "for v in (x) s = s + v; endfor",
	"keyed loop":           "for v, k in (x) s = s + k; endfor",
	"range loop":           "for v in [1..2] s = s + v; endfor",
	"while loop":           "while (0) endwhile",
	"catch":                "y = `x[1] ! E_RANGE';",
	"catch with default":   "y = `x[1] ! E_RANGE => 1';",
	"computed except":      "try x[1]; except (@c) y = 1; endtry",
	"computed catch codes": "y = `x[1] ! @c => 1';",
	"map literal":          "m = [\"a\" -> 1];",
	"computed verb name":   "y = player:(n)();",
}

func repeatSource(statement string, count int) []string {
	source := []string{"x = {{1, 2}, {3, 4}};", "c = {E_RANGE};", "n = \"v\";", "s = 0;"}
	for range count {
		source = append(source, statement)
	}
	return append(source, "return y;")
}

// TestManyTemporaryConstructsCompile covers verbs with more occurrences of a
// construct than there are local slots: Toast compiles `^`, `$` and the rest
// without variables, so the count is not limited.
func TestManyTemporaryConstructsCompile(t *testing.T) {
	for name, statement := range repeatedTemporaryConstructs {
		t.Run(name, func(t *testing.T) {
			program, diagnostics := New(nil).CompileMOO(repeatSource(statement, 300))
			if len(diagnostics) != 0 {
				t.Fatalf("diagnostics = %v", diagnostics)
			}
			if err := bytecode.VerifyProgram(program); err != nil {
				t.Fatalf("invalid bytecode: %v", err)
			}
			// Named locals plus one statement's worth of temporaries.
			if limit := len(program.VarNames) + 6; program.NumLocals > limit {
				t.Fatalf("NumLocals = %d, want at most %d", program.NumLocals, limit)
			}
		})
	}
}

// TestFittingProgramKeepsPerConstructTemporaries checks that a program whose
// temporaries fit compiles to the bytes it always did: a saved task is
// restored only when its source compiles to the program it ran.
func TestFittingProgramKeepsPerConstructTemporaries(t *testing.T) {
	compiler := New(nil)
	for name, statement := range repeatedTemporaryConstructs {
		t.Run(name, func(t *testing.T) {
			source := repeatSource(statement, 20)
			program, diagnostics := compiler.CompileMOO(source)
			if len(diagnostics) != 0 {
				t.Fatalf("diagnostics = %v", diagnostics)
			}
			text := ""
			for index, line := range source {
				if index > 0 {
					text += "\n"
				}
				text += line
			}
			parsed, err := parser.NewParser(text).ParseProgram()
			if err != nil {
				t.Fatal(err)
			}
			_, perConstruct, err := lowerOnce(compiler.builtinIDs, numberStatements(parsed, parser.ElseIfArms(text, parsed)), parsed, false, false, false)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(program.Code, perConstruct.Code) || program.NumLocals != perConstruct.NumLocals {
				t.Fatalf("fitting program changed: NumLocals %d, per-construct %d", program.NumLocals, perConstruct.NumLocals)
			}
		})
	}
}
