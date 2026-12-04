package dbtool

import "testing"

func TestEvalCreateRequiresObjectParent(t *testing.T) {
	for _, tc := range []struct {
		name, source, want string
	}{
		{"integer parent before invalid owner", "try return create(-1, #-2); except e (ANY) return e[1]; endtry", "=> E_TYPE\n"},
		{"integer parent", "try return create(-1); except e (ANY) return e[1]; endtry", "=> E_TYPE\n"},
		{"integer in parent list", "try return create({#1, -1}); except e (ANY) return e[1]; endtry", "=> E_TYPE\n"},
		{"numbered nothing parent", "return typeof(create(#-1)) == OBJ ? 1 | 0;", "=> 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, diag, err := runEval(t, evalStore(t), tc.source)
			if err != nil || diag != "" || out != tc.want {
				t.Fatalf("eval output = %q, diagnostics = %q, error = %v; want %q", out, diag, err, tc.want)
			}
		})
	}
}
