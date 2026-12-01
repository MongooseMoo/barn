package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestUnparseASTTruncatesDiagnosticAtRuneBoundary(t *testing.T) {
	ctx := &Execution{Registry: NewRegistry()}
	nodeType := strings.Repeat("é", 98) + "界"
	tree := types.NewList([]types.Value{astNode(nodeType)})
	result := builtinUnparseAST(ctx, []types.Value{tree})
	if result.Flow != types.FlowException || result.Error != types.E_INVARG {
		t.Fatalf("unparse_ast returned %+v, want E_INVARG", result)
	}
	want := "Invalid AST at [1]: \"" + strings.Repeat("é", 98)
	if got := result.ErrorMessage(); got != want {
		t.Errorf("unparse_ast error = %q, want %q", got, want)
	}
}

func TestASTDiagnosticTruncatesPathAtRuneBoundary(t *testing.T) {
	b := astBuilder{err: "bad node"}
	b.atKey(strings.Repeat("é", 99) + "界")
	want := "Invalid AST at ." + strings.Repeat("é", 99) + "...: bad node"
	if got := b.message(); got != want {
		t.Errorf("diagnostic = %q, want %q", got, want)
	}
}
