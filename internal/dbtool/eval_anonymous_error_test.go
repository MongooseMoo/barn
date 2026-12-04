package dbtool

import "testing"

func TestEvalPrintsAnonymousMissingPropertyReceiver(t *testing.T) {
	for _, access := range []string{"x.nexsd;", "x.nexsd = 1;"} {
		t.Run(access, func(t *testing.T) {
			source := `x = create(#-1, 1); try ` + access + ` except e (E_PROPNF)
  if (typeof(e[3][1]) != ANON || e[3][1] != x)
    return "wrong receiver";
  endif
  return e[1..3];
endtry`
			out, diag, err := runEval(t, evalStore(t), source)
			const want = "=> {E_PROPNF, \"Property not found: *anonymous*.nexsd\", {*anonymous*, \"nexsd\"}}\n"
			if err != nil || diag != "" || out != want {
				t.Fatalf("eval output = %q, diagnostics = %q, error = %v; want %q", out, diag, err, want)
			}
		})
	}
}
