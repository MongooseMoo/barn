package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestIncludeRTVarsCacheRefresh(t *testing.T) {
	session := &Session{runtime: newSessionRuntime()}
	if session.IncludeRTVars(nil) {
		t.Fatal("runtime variables enabled by default")
	}
	options := task.PendingServerOptions{IncludeRTVars: true}
	session.applyServerOptionsSnapshot(&options)
	options.IncludeRTVars = false
	if !session.IncludeRTVars(nil) {
		t.Fatal("runtime variable option was not loaded")
	}
	session.applyServerOptionsSnapshot(nil)
	if session.IncludeRTVars(nil) {
		t.Fatal("runtime variable option was not reset")
	}
}

func BenchmarkServerOptionsRead(b *testing.B) {
	session := NewSession(NewRegistry(), NoHost())
	b.Run("ListLimit", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if limit := session.GetMaxListValueBytes(); limit != defaultMaxListValueBytes {
					b.Errorf("list limit = %d, want %d", limit, defaultMaxListValueBytes)
				}
			}
		})
	})
	b.Run("ListAppend", func(b *testing.B) {
		args := []types.Value{types.NewList([]types.Value{types.NewInt(1)}), types.NewInt(2)}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			ctx := newTestExecutionForSession(session)
			for pb.Next() {
				if result := builtinListappend(ctx, args); !result.IsNormal() {
					b.Errorf("listappend failed: %v", result.Error)
				}
			}
		})
	})
}
