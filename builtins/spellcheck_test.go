package builtins

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestSpellcheckAvailability(t *testing.T) {
	for _, caps := range []config.Capabilities{0, config.DefaultCapabilities()} {
		r, err := NewRegistryFromDescriptors(caps, Descriptors())
		if err != nil {
			t.Fatal(err)
		}
		ctx := newTestExecutionForSession(NewSession(r, NoHost()))
		want := caps != 0 && aspellProvider() != nil
		_, featured := r.Presence()["builtin.spellcheck"]
		info := builtinFunctionInfo(ctx, []types.Value{types.NewStr("spellcheck")})
		if r.Has("spellcheck") != want || featured != want || info.IsNormal() != want {
			t.Fatalf("spellcheck at capabilities %d: callable %v, advertised %v, info %v, want %v", caps, r.Has("spellcheck"), featured, info, want)
		}
		if caps != 0 {
			slot := slices.Index(builtinLayout, "spellcheck")
			_, diagnostics := r.Compiler().CompileMOO([]string{`return spellcheck("house");`})
			if (len(diagnostics) == 0) != want {
				t.Fatalf("spellcheck compilation diagnostics = %v, want available %v", diagnostics, want)
			}
			if !want {
				if err := ctx.Session.CallByIDWithExecution(slot, ctx, []types.Value{types.NewStr("house")}).Error; err != types.E_VERBNF {
					t.Fatalf("call to vacant spellcheck slot = %v, want E_VERBNF", err)
				}
			}
			next := slot + 1
			if got := r.NameByID(next); got != "set_thread_mode" {
				t.Fatalf("builtin after spellcheck = %q", got)
			}
		}
	}
}
