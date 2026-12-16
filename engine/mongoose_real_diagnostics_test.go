package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/types"
)

func TestMongooseHomeRepairReadRetainsInvalidReceiver(t *testing.T) {
	database, err := dbformat.LoadDatabase(filepath.Join("..", "Test_conf.db"))
	if err != nil {
		t.Fatal(err)
	}
	store, _ := database.NewStoreFromDatabase()
	s := NewRuntime(store)
	defer s.Stop()

	bad := s.Eval(2, []string{strings.Replace(mongooseHomeRepair, "players()", "{#999999}", 1)})
	if bad.Result.Flow != types.FlowException || bad.Result.Error != types.E_INVIND {
		t.Fatalf("invalid receiver returned %s, want E_INVIND", bad.CommandOutput())
	}
	if got := mongooseHomeRepairReadFailure(bad.Result); !strings.HasPrefix(got, `{"home read", #999999, 0, {E_INVIND,`) {
		t.Fatalf("private diagnostic = %s, want the receiver, failed validity and original error", got)
	}
	if got := bad.CommandOutput(); strings.Contains(got, "999999") {
		t.Fatalf("rendered eval leaked the private receiver: %s", got)
	}
	probe := strings.Replace(mongooseHomeRepair, "players()", "{create($nothing)}", 1)
	missing := s.Eval(2, []string{strings.Replace(probe, "return {length(repaired), repaired};", "return h == $nothing && !repaired;", 1)})
	if got := missing.CommandOutput(); got != "{1, 1}" {
		t.Fatalf("missing home returned %s, want unchanged fallback", got)
	}
}

func TestMongooseResidentSampleUnits(t *testing.T) {
	for _, tc := range []struct {
		name, output, goos string
		pageSize           int
		bytes              uint64
	}{
		// Raw original-checkpoint readings from issue 279's offline evals.
		{"linux-4k", "{1, 132473.0}", "linux", 4096, 542609408},
		{"linux-16k", "{1, 132473.0}", "linux", 16384, 2170437632},
		{"windows", "{1, 557805568.0}", "windows", 4096, 557805568},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseResidentSample(tc.output, tc.goos, tc.pageSize)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.bytes {
				t.Fatalf("resident bytes = %d, want %d", got, tc.bytes)
			}
		})
	}
}

func TestRealCommandCompletionRetainsExceptionFramesAfterUnwind(t *testing.T) {
	tk := NewTask(42, 83, 1000, 1)
	tk.Done = make(chan struct{})
	result := types.Result{Flow: types.FlowException, Error: types.E_NACC, CallStack: []types.ActivationFrame{
		{This: 83, VerbLoc: 36, Verb: "home", Programmer: 83, Player: 83, LineNumber: 15},
		{This: 83, VerbLoc: 2200, Verb: "moveto", Programmer: 36, Player: 83, LineNumber: 10,
			SourceLine: `secret = "private-diagnostic-sentinel";`, Args: []types.Value{types.NewStr("private-argument-sentinel")}},
	}}
	c := realCommandCompletion{task: tk, result: make(chan types.Result, 1)}
	c.result <- result
	close(tk.Done)
	// reportUncaughtException clears the live stack before the command waits.
	if len(tk.GetCallStack()) != 0 {
		t.Fatal("fixture unexpectedly has a live stack")
	}
	ok, failure := c.wait(context.Background())
	if ok || !strings.HasPrefix(failure, "uncaught:E_NACC") {
		t.Fatalf("unexpected classification: %v %q", ok, failure)
	}
	for _, want := range []string{"task=42", `"verbloc":2200`, `"verb":"moveto"`, `"line":10`, `"programmer":36`, `"player":83`} {
		if !strings.Contains(failure, want) {
			t.Errorf("exception identity missing %s: %s", want, failure)
		}
	}
	if strings.Contains(failure, "private-") {
		t.Fatal("diagnostics exposed source or argument payloads")
	}
}

func TestRealCommandTimeoutRetainsFrameIdentityWithoutPayloads(t *testing.T) {
	for _, test := range []struct {
		prefix, executionGate string
		active                bool
	}{
		{prefix: "timeout:", executionGate: `"execution_active":false`},
		{prefix: "unsettled:", executionGate: `"execution_active":true`, active: true},
	} {
		t.Run(test.prefix, func(t *testing.T) {
			tk := NewTask(43, 83, 1000, 1)
			tk.Done = make(chan struct{})
			tk.CallStack = []types.ActivationFrame{{This: 83, VerbLoc: 2200, Verb: "loc_enter", Programmer: 36,
				Player: 83, LineNumber: 7, SourceLine: `secret = "private-timeout-sentinel";`}}
			if test.active {
				if !tk.StartExecution() || !tk.ReadinessSnapshot().ExecutionActive {
					t.Fatal("task did not acquire execution")
				}
				t.Cleanup(func() {
					tk.SetExecutionActive(false)
					tk.CloseDoneIfSettled()
				})
			}
			c := realCommandCompletion{task: tk}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			ok, failure := c.wait(ctx)
			if ok || !strings.HasPrefix(failure, test.prefix) {
				t.Fatalf("unexpected classification: %v %q", ok, failure)
			}
			select {
			case <-tk.Done:
				if test.active {
					t.Fatal("the active task settled before its slice ended")
				}
			default:
				if !test.active {
					t.Fatal("the inactive task did not settle on cancellation")
				}
			}
			if !strings.Contains(failure, `"verbloc":2200`) || !strings.Contains(failure, `"programmer":36`) {
				t.Errorf("timeout lost frame identity: %s", failure)
			}
			if !strings.Contains(failure, `"admission_pending":false`) || !strings.Contains(failure, test.executionGate) {
				t.Fatalf("timeout omitted readiness gates: %s", failure)
			}
			if strings.Contains(failure, "private-") {
				t.Fatal("timeout exposed source payload")
			}
		})
	}
}
