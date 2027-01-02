package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPCRELiteralReplacement(t *testing.T) {
	ctx := newTestExecution()
	for spec, want := range map[string]string{
		"s/[0-9]+/x/g":      "id:x item x",
		"s/[0-9]+/x/":       "id:x item 82",
		"s/[^0-9]+//g":      "1182",
		"s/[0-9]+?/x/g":     "id:xx item xx",
		"s/([0-9]+)/<$1>/g": "id:<11> item <82>",
		"s/[A-Z]+/x/gi":     "x:11 x 82",
		"s/[0-9]+/[$&]/g":   "id:[11] item [82]",
	} {
		got := builtinPcreReplace(ctx, []types.Value{types.NewStr("id:11 item 82"), types.NewStr(spec)})
		if !got.IsNormal() || got.Val.Str() != want {
			t.Errorf("%s: %+v, want %q", spec, got, want)
		}
	}
}

func BenchmarkPCREGlobalLiteral(b *testing.B) {
	ctx := newTestExecution()
	args := []types.Value{types.NewStr(strings.Repeat("id:11 item ", 256) + " END"), types.NewStr("s/[0-9]+/x/g")}
	for b.Loop() {
		builtinPcreReplace(ctx, args)
	}
}
