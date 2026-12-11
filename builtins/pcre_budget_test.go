package builtins

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestPcreMatchChecksResultListBudget(t *testing.T) {
	for _, mode := range []struct {
		name string
		all  int64
	}{
		{"first match", 0},
		{"all matches", 1},
	} {
		t.Run(mode.name, func(t *testing.T) {
			const subject, pattern = "a a", "(a)"
			want := pcreMatchList(t, subject, pattern, 1, mode.all)
			args := []types.Value{types.NewStr(subject), types.NewStr(pattern), types.NewInt(1), types.NewInt(mode.all)}
			ctx := newTestExecution()
			limits := &task.PendingServerOptions{MaxListValueBytes: types.ValueBytes(want), MaxConcatCatchable: true}
			ctx.PendingEffects = []task.PendingEffect{{Kind: task.PendingEffectServerOptions, ServerOptions: limits}}
			if result := admitTestBuiltin("pcre_match", ctx, args); !result.IsNormal() || !result.Val.Equal(want) {
				t.Fatalf("pcre_match at budget = %+v, want %v", result, want)
			}
			limits.MaxListValueBytes--
			assertQuota(t, "pcre_match below list size", admitTestBuiltin("pcre_match", ctx, args))
		})
	}
}

func TestPcreSearchHonorsElapsedBudget(t *testing.T) {
	const subject = "a a"
	re, err := cachedPCREPattern("(a)", true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	expired := time.Now().Add(-time.Second)
	for _, global := range []bool{false, true} {
		if result := pcreMatch(ctx, re, types.NewStr(subject), global, expired); !result.IsError() || result.Error != types.E_INVARG {
			t.Errorf("match with expired budget (global %v) = %+v, want E_INVARG", global, result)
		}
		parts := []pcrsPart{{text: "x", group: -1}}
		if result := pcreReplace(ctx, re, subject, parts, global, expired); !result.IsError() || result.Error != types.E_INVARG {
			t.Errorf("replace with expired budget (global %v) = %+v, want E_INVARG", global, result)
		}
		want := "x a"
		if global {
			want = "x x"
		}
		if result := pcreReplace(ctx, re, subject, parts, global, time.Now().Add(time.Minute)); !result.IsNormal() || result.Val.Str() != want {
			t.Errorf("replace with available budget (global %v) = %+v, want %q", global, result, want)
		}
	}
}
