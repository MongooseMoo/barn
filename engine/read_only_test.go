package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
)

func TestReadPrediction(t *testing.T) {
	c := compiler.NewWithBuiltinEffects(map[string]int{"foo": 0, "bar": 1}, nil, []bool{true, false})
	leaf := bytecode.ProgramNoDirectWrites | bytecode.ProgramLeafReadOnly
	for source, want := range map[string]bytecode.ProgramFlags{
		"return this.name;":        leaf,
		"return foo();":            leaf,
		"return bar();":            0,
		"return this:look();":      bytecode.ProgramNoDirectWrites,
		"this.x = 1;":              0,
		"fork (0) return; endfork": 0,
	} {
		p, diags := c.CompileMOO([]string{source})
		if len(diags) > 0 || p.Flags != want {
			t.Fatalf("effects for %s: %v %v", source, p, diags)
		}
		task := NewTaskFull(1, 0, p, 10000, 10)
		task.VerbName = "display"
		var hints readHints
		if pred := hints.predict(task); pred.hint != (want == leaf) {
			t.Fatal("initial hint")
		}
		hints.predict(task).record(false)
		for range readStreak {
			pred := hints.predict(task)
			if pred.hint {
				t.Fatal("early promotion")
			}
			pred.record(true)
		}
		pred := hints.predict(task)
		if !pred.hint {
			t.Fatal("streak ignored")
		}
		pred.record(false)
		if hints.predict(task).hint {
			t.Fatal("write failed to suppress prediction")
		}
	}
}
