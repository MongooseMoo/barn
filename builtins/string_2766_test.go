package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPCRESubjectClassification(t *testing.T) {
	for _, tc := range []struct {
		s          string
		utf, ascii bool
	}{
		{"", false, true}, {"id:11", false, true}, {"id:é", true, false}, {"id:\xff", false, false},
	} {
		options, ascii := classifyPCREText(tc.s)
		if (options != 0) != tc.utf || ascii != tc.ascii {
			t.Fatalf("%q: options=%d, ascii=%v", tc.s, options, ascii)
		}
		if tc.s != "" {
			got := pcreMatchList(t, tc.s, "id:", 1, 0)
			if got.Len() != 1 {
				t.Fatalf("%q: %v", tc.s, got)
			}
		}
	}
}

func BenchmarkPCREFirstLiteral(b *testing.B) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr(strings.Repeat("id:11 item ", 256) + " END"), types.NewStr("id:"), types.NewInt(1), types.NewInt(0)}
	for b.Loop() {
		builtinPcreMatch(ctx, args)
	}
}
