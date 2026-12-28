package engine

import "testing"

// Both paths execute the same wrapper. Only the route into it differs.
func BenchmarkProtectedBuiltinDispatch(b *testing.B) {
	for _, tc := range []struct {
		name string
		call string
	}{
		{"Builtin", "valid(#0)"},
		{"Verb", "#0:bf_valid(#0)"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s := NewRuntime(protectedRedirectStore(b))
			defer s.Stop()
			if got := s.EvalCommandOutput(2, protectValidSetup+"return 1;"); got != "{1, 1}" {
				b.Fatal(got)
			}
			code := "n = 0; for i in [1..1000] n = n + " + tc.call + "; endfor return n;"
			if got := s.EvalCommandOutput(2, code); got != "{1, 11000}" {
				b.Fatal(got)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := s.EvalCommandOutput(2, code); got != "{1, 11000}" {
					b.Fatal(got)
				}
			}
		})
	}
}

// A wrapper that screens its arguments and forwards them is the usual kind.
// "Declined" ends in a builtin that needs the wrapper's own activation.
func BenchmarkProtectedWrapperShapes(b *testing.B) {
	for _, tc := range []struct{ name, builtin, wrapper, call string }{
		{"TryForward", "valid", `if (typeof(args[1]) == MAP) return 1; endif try return valid(@args); except (E_TYPE) return 0; endtry`, "valid(#0)"},
		{"ForwardList", "isa", `if (typeof(args[1]) == MAP) return 0; endif if (typeof(args[2]) == MAP) return 0; endif return isa(@args);`, "isa(#0, #0)"},
		{"CatchForward", "max", "try if (!args) raise(E_ARGS); elseif (`(m = args[1]) ^ 0 ! E_TYPE => 0') m = max(@args); else m = 0; endif except (ANY) return 0; endtry return m;", "max(1, 0, 1)"},
		{"Declined", "valid", `if (typeof(args[1]) == MAP) return 1; endif return valid(caller_perms());`, "valid(#0)"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s := NewRuntime(protectedRedirectStore(b))
			defer s.Stop()
			setup := `add_property(#1, "protect_` + tc.builtin + `", 1, {player, "r"});` +
				`add_verb(#0, {player, "rxd", "bf_` + tc.builtin + `"}, {"this", "none", "this"});` +
				`set_verb_code(#0, "bf_` + tc.builtin + `", {"` + tc.wrapper + `"}); load_server_options(); return 1;`
			if got := s.EvalCommandOutput(2, setup); got != "{1, 1}" {
				b.Fatal(got)
			}
			code := "n = 0; for i in [1..1000] n = n + " + tc.call + "; endfor return n;"
			if got := s.EvalCommandOutput(2, code); got != "{1, 1000}" {
				b.Fatal(got)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := s.EvalCommandOutput(2, code); got != "{1, 1000}" {
					b.Fatal(got)
				}
			}
		})
	}
}
