package compiler

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
)

// A verb past what uint16 local operands can name reports the wide limit,
// not the one-byte one it was lowered again to escape.
func TestWideLocalsLimitDiagnostic(t *testing.T) {
	source := make([]string, 0, bytecode.MaxWideLocals+1)
	for i := 0; i <= bytecode.MaxWideLocals; i++ {
		source = append(source, fmt.Sprintf("v%d = 0;", i))
	}
	_, diagnostics := New(nil).CompileMOO(source)
	want := fmt.Sprintf("too many local variables (max %d including compiler temporaries)", bytecode.MaxWideLocals)
	if len(diagnostics) != 1 || diagnostics[0].Message != want {
		t.Fatalf("diagnostics = %v, want %q", diagnostics, want)
	}
}
