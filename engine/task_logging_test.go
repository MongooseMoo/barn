package engine

import (
	"io"
	"log/slog"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
)

func TestServerLogUsesTaskIDAndCurrentActivation(t *testing.T) {
	store := newConflictTestStore(t)
	admissionVerb(t, store, "log_outer",
		`server_log("outer before");`,
		`this:log_inner();`,
		`server_log("outer after");`,
		`return task_id();`)
	admissionVerb(t, store, "log_inner", `server_log("inner");`, "return 0;")
	rt := NewRuntime(store)
	defer rt.Stop()

	var taskID int64
	records := captureRecords(t, func() {
		result, err := rt.RunServerVerbTask(0, "log_outer", nil, 0)
		if err != nil || result.IsError() {
			t.Fatalf("log_outer result = %+v, error = %v", result, err)
		}
		taskID = result.Val.Int()
	})
	if taskID == 0 {
		t.Fatal("server hook did not run with a task ID")
	}
	wantVerbs := []string{"log_outer", "log_inner", "log_outer"}
	var logs []map[string]any
	for _, record := range records {
		if record["src"] == "server_log" {
			logs = append(logs, record)
		}
	}
	if len(logs) != len(wantVerbs) {
		t.Fatalf("server_log records = %#v, want three", logs)
	}
	for i, record := range logs {
		if record["task_id"] != float64(taskID) || record["verb"] != wantVerbs[i] || record["player"] != float64(0) {
			t.Errorf("record %d = %#v, want task %d, player 0, verb %s", i, record, taskID, wantVerbs[i])
		}
	}
}

func BenchmarkTaskContextDependenciesWithoutLogging(b *testing.B) {
	prior := slog.Default()
	defer slog.SetDefault(prior)
	slog.SetDefault(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	rt := NewRuntime(dbstore.NewStore())
	defer rt.Stop()
	b.ReportAllocs()
	for b.Loop() {
		tk := NewTaskFull(1, 0, nil, 1000, 1)
		rt.populateContextDependencies(tk.Context)
	}
}
