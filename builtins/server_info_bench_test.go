package builtins

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestEncodeEnvValueMatchesBoundedEncoding(t *testing.T) {
	for _, value := range []string{"", "/home/q", "a~b", "tab\there", "caf\xc3\xa9", "\x7f"} {
		for _, limit := range []int{0, 1, 3, 7, 8, 100} {
			got, gotOK := encodeEnvValue(value, limit)
			want, wantOK := encodeRawToBinaryBounded([]byte(value), limit)
			if got != want || gotOK != wantOK {
				t.Errorf("encodeEnvValue(%q, %d) = %q, %t; want %q, %t", value, limit, got, gotOK, want, wantOK)
			}
		}
	}
}

// BenchmarkServerInfoBuiltins times the server-information builtins through
// the registry call path, with task_id() as the zero-argument reference.
func BenchmarkServerInfoBuiltins(b *testing.B) {
	cases := []struct {
		name string
		args []types.Value
	}{
		{"task_id", nil},
		{"server_version", nil},
		{"queue_info", nil},
		{"threads", nil},
		{"file_handles", nil},
		{"sqlite_handles", nil},
		{"waif_stats", nil},
		{"pcre_cache_stats", nil},
		{"connected_players", nil},
		{"usage", nil},
		{"getenv", []types.Value{types.NewStr("HOME")}},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			s := NewSession(NewRegistry(), NoHost())
			defer s.Close()
			ctx := newTestExecutionForSession(s)
			ctx.Store = dbstore.NewStore()
			setProgrammerWizard(ctx.Context, true)
			ctx.Player = 2
			id, ok := s.Registry().GetID(c.name)
			if !ok {
				b.Skipf("%s not registered", c.name)
			}
			if r := s.CallByIDWithExecution(id, ctx, c.args); !r.IsNormal() {
				b.Fatalf("%s: %v", c.name, r.Error)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.CallByIDWithExecution(id, ctx, c.args)
			}
		})
	}
}
