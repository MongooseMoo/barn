package builtins

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestASTFindRequiresExactCase(t *testing.T) {
	node := types.NewMap([][2]types.Value{astField("TYPE", types.NewStr("return")), astField("value", types.NewInt(1))})
	if _, ok := astFind(node, "type"); ok {
		t.Error("lowercase lookup matched uppercase AST field")
	}
	if got, ok := astFind(node, "value"); !ok || got.Int() != 1 {
		t.Errorf("exact AST field lookup = %v, %v, want 1, true", got, ok)
	}
}

func TestParseASTKeepsColdAndWarmResults(t *testing.T) {
	ctx := &Execution{Registry: NewRegistry()}
	lines := []string{
		"if (0)", "  return 0;", "elseif (1)", "  return length({1});", "else",
		"  if (1)", "    return 2;", "  endif", "endif",
	}
	values := make([]types.Value, len(lines))
	for i, line := range lines {
		values[i] = types.NewStr(line)
	}
	args := []types.Value{types.NewList(values)}
	want := sourceAST(lines)
	if want.IsError() {
		t.Fatalf("parse source control: %s", want.ErrorMessage())
	}
	arms, _ := astFind(want.Val.Get(1), "arms")
	otherwise, _ := astFind(want.Val.Get(1), "else")
	nestedArms, _ := astFind(otherwise.Get(1), "arms")
	if arms.Len() != 2 || nestedArms.Len() != 1 {
		t.Fatalf("AST branch counts = %d sibling, %d nested", arms.Len(), nestedArms.Len())
	}
	if got := builtinUnparseAST(ctx, []types.Value{want.Val}); got.IsError() || !got.Val.Equal(args[0]) {
		t.Fatalf("unparse_ast = %v, want %v", got, args[0])
	}
	for _, run := range []string{"cold", "warm"} {
		got := builtinParseAST(ctx, args)
		if got.IsError() || !got.Val.Equal(want.Val) {
			t.Fatalf("%s parse_ast = %v, want %v", run, got, want)
		}
	}
	invalid := []types.Value{types.NewList([]types.Value{types.NewStr("return no_such_builtin();")})}
	if got := builtinParseAST(ctx, invalid); got.Error != types.E_INVARG || !strings.Contains(got.ErrorMessage(), "no_such_builtin") {
		t.Fatalf("parse_ast missing builtin = %v", got)
	}
}

func BenchmarkASTFindField(b *testing.B) {
	node := astNode("if", astField("body", types.NewList(nil)), astField("condition", types.NewInt(1)))
	astFind(node, "type")
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := astFind(node, "body"); !ok {
			b.Fatal("AST field not found")
		}
	}
}

func BenchmarkParseASTCold(b *testing.B) {
	ctx := &Execution{Registry: NewRegistry()}
	prefix := strings.Repeat("n = n + 1; ", 32)
	iteration := 0
	b.ReportAllocs()
	for b.Loop() {
		// Unique source keeps construction on the cold compilation path.
		code := types.NewList([]types.Value{types.NewStr("n = " + strconv.Itoa(iteration) + "; " + prefix + "return n;")})
		if result := builtinParseAST(ctx, []types.Value{code}); result.IsError() {
			b.Fatal(result.ErrorMessage())
		}
		iteration++
	}
}
