package engine

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestReadPredictionDoesNotSpendObjectNumber(t *testing.T) {
	store := newBoundaryTestStore(t)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1)
	defer s.Stop()
	task := elleTask(t, s, 78002, `before = max_object();
		first = toobj(toint(before) + 1);
		o = create(#-1);
		recycle(o);
		reset_max_object();
		again = create(#-1);
		return o == first && again == first && valid(again);`)
	task.VerbName = "read_mostly"
	for range readStreak {
		s.readHints.predict(task).record(true)
	}
	if !s.readHints.predict(task).hint {
		t.Fatal("prediction did not warm")
	}
	if err := s.runTask(task); err != nil {
		t.Fatal(err)
	}
	if task.Result.Flow != types.FlowReturn || !task.Result.Val.Truthy() {
		t.Fatalf("speculation changed object numbers: %+v", task.Result)
	}
}

func TestReadPredictionRetriesBeforeEffect(t *testing.T) {
	store := newBoundaryTestStore(t)
	desc, calls := bumpReadValueLiveOnce(t, store)
	s := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{}, 1, desc)
	defer s.Stop()
	var logs bytes.Buffer
	task := elleTask(t, s, 78001, `before=#0.read_value;
		bump_read_value_live_once();
		server_log("after-retry");
		return before;`)
	task.VerbName = "read_mostly"
	task.Context.Log = slog.New(slog.NewTextHandler(&logs, nil))
	for range readStreak {
		s.readHints.predict(task).record(true)
	}
	if !s.readHints.predict(task).hint {
		t.Fatal("prediction did not warm")
	}
	if err := s.runTask(task); err != nil {
		t.Fatal(err)
	}
	if task.Result.Flow != types.FlowReturn || task.Result.Val.Int() != 1 || *calls != 2 ||
		strings.Count(logs.String(), "after-retry") != 1 || store.CommitRetries() != 0 {
		t.Fatalf("result=%v calls=%d log=%q contention retries=%d", task.Result, *calls, logs.String(), store.CommitRetries())
	}
	assertCommitGateReleased(t, store)
}

func TestReadPrediction(t *testing.T) {
	c := compiler.NewWithBuiltinEffects(map[string]int{"foo": 0, "bar": 1}, nil, []bool{true, false})
	leaf := bytecode.ProgramNoDirectWrites | bytecode.ProgramLeafReadOnly
	for source, want := range map[string]bytecode.ProgramFlags{
		"return this.name;":        leaf,
		"return foo();":            leaf,
		"return bar();":            0,
		"return this:look();":      bytecode.ProgramNoDirectWrites,
		"this.x = 1;":              0,
		"fork (0) return; endfork": 0,
	} {
		p, diags := c.CompileMOO([]string{source})
		if len(diags) > 0 || p.Flags != want {
			t.Fatalf("effects for %s: %v %v", source, p, diags)
		}
		task := NewTaskFull(1, 0, p, 10000, 10)
		task.VerbName = "display"
		var hints readHints
		if pred := hints.predict(task); pred.hint != (want == leaf) {
			t.Fatal("initial hint")
		}
		hints.predict(task).record(false)
		for range readStreak {
			pred := hints.predict(task)
			if pred.hint {
				t.Fatal("early promotion")
			}
			pred.record(true)
		}
		pred := hints.predict(task)
		if !pred.hint {
			t.Fatal("streak ignored")
		}
		pred.record(false)
		if hints.predict(task).hint {
			t.Fatal("write failed to suppress prediction")
		}
	}
}
