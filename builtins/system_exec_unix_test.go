//go:build linux

package builtins

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// execScripts writes the named shell scripts to executables/ in a new
// directory and returns a wizard execution and a call of exec() on them.
func execScripts(t *testing.T, scripts map[string]string) (*Execution, func(args ...types.Value) types.Result) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir("executables", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range scripts {
		if err := os.WriteFile("executables/"+name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)
	return ctx, func(args ...types.Value) types.Result { return admitTestBuiltin("exec", ctx, args) }
}

func execStrings(parts ...string) types.Value {
	values := make([]types.Value, len(parts))
	for i, part := range parts {
		values[i] = types.NewStr(part)
	}
	return types.NewList(values)
}

// Each want is what ToastStunt 2.8.1 returns for the same script.
func TestBuiltinExecResultsMatchToast(t *testing.T) {
	ctx, run := execScripts(t, map[string]string{
		// WEXITSTATUS of a status that says "killed by a signal" is 0.
		"signal": "#!/bin/sh\necho out\nkill -9 $$\n",
		"term":   "#!/bin/sh\necho out\nkill $$\n",
		// The result is taken when the program exits, whoever holds its pipes.
		"behind": "#!/bin/sh\necho first\n(/bin/sleep 6; echo late) &\nexit 3\n",
		"large":  "#!/bin/sh\n/usr/bin/head -c 300000 /dev/zero | /usr/bin/tr '\\0' x\n/bin/sleep 6 &\n",
		"noexec": "#!/bin/sh\necho no\n",
		"noform": "echo no\n",
		"nointp": "#!/no/such/interpreter\n",
		"env":    "#!/bin/sh\n/usr/bin/tr '\\0' ';' < /proc/$$/environ\n",
	})
	if err := os.Chmod("executables/noexec", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", "executables/argv"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []types.Value
		want string
	}{
		{[]types.Value{execStrings("signal")}, `{0, "out~0A", ""}`},
		{[]types.Value{execStrings("term")}, `{0, "out~0A", ""}`},
		{[]types.Value{execStrings("behind")}, `{3, "first~0A", ""}`},
		{[]types.Value{execStrings("large")}, `{0, "` + strings.Repeat("x", 300000) + `", ""}`},
		{[]types.Value{execStrings("noexec")}, `{255, "", "execve: Permission denied~0A"}`},
		{[]types.Value{execStrings("noform")}, `{255, "", "execve: Exec format error~0A"}`},
		{[]types.Value{execStrings("nointp")}, `{255, "", "execve: No such file or directory~0A"}`},
		{[]types.Value{execStrings("argv", "-c", "echo $0")}, `{0, "argv~0A", ""}`},
		{
			[]types.Value{execStrings("env"), types.NewStr(""), execStrings("PATH=/mine", "A=1", "junk", "A=2")},
			`{0, "PATH=/bin:/usr/bin;PATH=/mine;A=1;junk;A=2;", ""}`,
		},
		{[]types.Value{execStrings("env")}, `{0, "PATH=/bin:/usr/bin;", ""}`},
	} {
		started := time.Now()
		res := run(tc.args...)
		if !res.IsNormal() || res.Val.String() != tc.want {
			t.Errorf("exec(%v) = %.300s, want %.300s", tc.args, res.Val, tc.want)
		}
		if elapsed := time.Since(started); elapsed > 4*time.Second {
			t.Errorf("exec(%v) took %v", tc.args, elapsed)
		}
	}
	if got := ctx.Session.runtime.execRunning.Load(); got != 0 {
		t.Errorf("programs counted as running after every exec = %d", got)
	}
	// A regular file named with a trailing slash does not exist (ENOTDIR).
	if res := run(execStrings("env/")); !res.IsError() || res.Val.String() != `{E_INVARG, "Does not exist", 0}` {
		t.Errorf("exec of a file as a directory = %+v", res)
	}
}

// EXEC_MAX_PROCESSES: a program past 256 running ones is refused with E_QUOTA.
func TestBuiltinExecRefusesPastMaxProcesses(t *testing.T) {
	ctx, run := execScripts(t, map[string]string{"true": "#!/bin/sh\n"})
	running := &ctx.Session.runtime.execRunning
	running.Store(256)
	if res := run(execStrings("true")); !res.IsError() || res.Error != types.E_QUOTA {
		t.Fatalf("exec with 256 programs running = %+v, want E_QUOTA", res)
	}
	running.Store(255)
	if res := run(execStrings("true")); !res.IsNormal() {
		t.Fatalf("exec with 255 programs running = %+v", res)
	}
	if got := running.Load(); got != 255 {
		t.Fatalf("programs counted as running = %d, want 255", got)
	}
}

// fork_and_exec raises E_EXEC at once when it cannot make its pipes.
func TestBuiltinExecRaisesWhenPipesFail(t *testing.T) {
	ctx, run := execScripts(t, map[string]string{"true": "#!/bin/sh\n"})
	taskValue := task.NewState(1, ctx.Programmer, 1000, 1)
	taskValue.SetState(task.TaskRunning)
	ctx.Task = taskValue
	ctx.CanSuspend = true
	wireTestTaskHost(ctx)
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: 3, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	res := run(execStrings("true"))
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	if !res.IsError() || res.Error != types.E_EXEC {
		t.Fatalf("exec without file descriptors = %+v, want E_EXEC", res)
	}
	if got := taskValue.GetState(); got != task.TaskRunning {
		t.Fatalf("task state = %v, want it still running", got)
	}
	if got := ctx.Session.runtime.execRunning.Load(); got != 0 {
		t.Fatalf("programs counted as running = %d, want 0", got)
	}
}

// exec_waiter_suspender logs each program it starts with its environment.
func TestBuiltinExecLogsProgram(t *testing.T) {
	ctx, run := execScripts(t, map[string]string{"true": "#!/bin/sh\n"})
	var out bytes.Buffer
	ctx.Log = slog.New(slog.NewTextHandler(&out, nil))
	run(execStrings("true", "arg"), types.NewStr(""), execStrings("SPLOG=1"))
	if got := out.String(); !strings.Contains(got, `msg="EXEC: executables/true (`) || !strings.Contains(got, `) [PATH=/bin:/usr/bin] [SPLOG=1]"`) {
		t.Fatalf("log = %s", got)
	}
}
