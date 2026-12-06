package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestFunctionInfoSharedRegistry(t *testing.T) {
	registry := NewRegistry()
	stock := newTestExecutionForSession(NewSession(registry, NoHost()))
	fork := newTestExecutionForSession(NewSession(registry, NoHost()))
	fork.RuntimeOptions.ValidIncarnation = true
	fork.RuntimeOptions.PromoteNumbers = true

	for _, ctx := range []*Execution{stock, fork, stock} {
		all, ok := ctx.Session.CallByNameWithExecution("function_info", ctx, nil)
		if !ok || !all.IsNormal() {
			t.Fatalf("function_info() failed: %v", all)
		}
		previous := ""
		seen := make(map[string]string)
		for _, entry := range all.Val.Elements() {
			name := entry.Get(1)
			if name.Str() <= previous {
				t.Fatalf("function_info() is out of order at %q after %q", name.Str(), previous)
			}
			previous = name.Str()
			named, ok := ctx.Session.CallByNameWithExecution("function_info", ctx, []types.Value{name})
			if !ok || !named.IsNormal() || !named.Val.Equal(entry) {
				t.Fatalf("function_info(%s) = %v, want %v", name, named, entry)
			}
			if previous == "sqrt" || previous == "valid" {
				seen[previous] = entry.String()
			}
		}
		wantSqrt, wantValid := `{"sqrt", 1, 1, {9}}`, `{"valid", 1, 1, {-1}}`
		if ctx == fork {
			wantSqrt, wantValid = `{"sqrt", 1, 1, {-2}}`, `{"valid", 1, 2, {-1, 2}}`
		}
		if seen["sqrt"] != wantSqrt || seen["valid"] != wantValid {
			t.Fatalf("option signatures = %v, want %s and %s", seen, wantSqrt, wantValid)
		}
	}
}

func BenchmarkFunctionInfo(b *testing.B) {
	ctx := newTestExecution()
	for _, tc := range []struct {
		name        string
		incarnation bool
		args        []types.Value
	}{
		{name: "all"},
		{name: "all_incarnation", incarnation: true},
		{name: "named", args: []types.Value{types.NewStr("length")}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx.RuntimeOptions.ValidIncarnation = tc.incarnation
			for b.Loop() {
				result, found := ctx.Session.CallByNameWithExecution("function_info", ctx, tc.args)
				if !found || !result.IsNormal() || result.Val.Len() == 0 {
					b.Fatal("function_info did not return a nonempty list")
				}
			}
		})
	}
}
