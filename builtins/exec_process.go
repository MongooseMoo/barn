package builtins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// execMaxProcesses is Toast's EXEC_MAX_PROCESSES (options.h).
const execMaxProcesses = 256

// execProcess is a program started by exec() and the server's ends of its
// output pipes. os/exec is not used: it drops repeated environment entries and
// waits for every process that holds a pipe, where Toast passes the entries
// as given and has its result when the program exits.
type execProcess struct {
	process        *os.Process
	stdout, stderr *os.File
}

// startExecProcess is Toast's fork_and_exec (exec.cc). When the program cannot
// be executed there is no process and result is what Toast's child reports:
// status 255 with perror("execve") on its error output. err means that no
// child could be made, which Toast raises as E_EXEC.
func startExecProcess(path string, argv, environment []string, input []byte) (process *execProcess, result types.Value, err error) {
	if runtime.GOOS == "windows" {
		if lower := strings.ToLower(path); strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") {
			shell, err := exec.LookPath("cmd.exe")
			if err != nil {
				return nil, types.None, err
			}
			argv = append([]string{"cmd.exe", "/c", path}, argv[1:]...)
			path = shell
		}
		// Windows programs do not start without it.
		environment = append(slices.Clip(environment), "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	}

	var pipes [3][2]*os.File // the program's input, output and error output
	for i := range pipes {
		r, w, err := os.Pipe()
		if err != nil {
			closeExecPipes(pipes[:i])
			return nil, types.None, err
		}
		pipes[i] = [2]*os.File{r, w}
	}
	stdin, stdout, stderr := pipes[0], pipes[1], pipes[2]
	proc, err := os.StartProcess(path, argv, &os.ProcAttr{
		Env:   environment,
		Files: []*os.File{stdin[0], stdout[1], stderr[1]},
	})
	if err != nil {
		closeExecPipes(pipes[:])
		for _, shortage := range []error{syscall.EAGAIN, syscall.ENOMEM, syscall.EMFILE, syscall.ENFILE} {
			if errors.Is(err, shortage) {
				return nil, types.None, err
			}
		}
		var output strings.Builder
		appendFileText(&output, []byte("execve: "+fileStrerror(err)+"\n"), true, -1)
		return nil, execResult(255, "", output.String()), nil
	}
	_ = stdin[0].Close()
	_ = stdout[1].Close()
	_ = stderr[1].Close()
	go func() {
		// This ends when nothing can read the pipe any more, which may be after
		// the program's exit if it left a process holding its input.
		_, _ = stdin[1].Write(input)
		_ = stdin[1].Close()
	}()
	return &execProcess{process: proc, stdout: stdout[0], stderr: stderr[0]}, types.None, nil
}

func closeExecPipes(pipes [][2]*os.File) {
	for _, pipe := range pipes {
		_ = pipe[0].Close()
		_ = pipe[1].Close()
	}
}

func execResult(status int, stdout, stderr string) types.Value {
	return types.NewList([]types.Value{types.NewInt(int64(status)), types.NewStr(stdout), types.NewStr(stderr)})
}

// wait returns Toast's {exit status, stdout, stderr} once the program exits,
// with the output its pipes hold at that time. Ending ctx (kill_task, server
// shutdown) kills the program and is an error, and so is output longer than
// limit.
func (p *execProcess) wait(ctx context.Context, limit int) types.Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = p.process.Kill() })
	defer stop()

	stdout := execOutput{limit: limit, cancel: cancel}
	stderr := execOutput{limit: limit, cancel: cancel}
	finishStdout := stdout.collect(p.stdout)
	finishStderr := stderr.collect(p.stderr)
	state, err := p.process.Wait()
	finishStdout()
	finishStderr()
	if stdout.overflow || stderr.overflow {
		return types.Err(types.E_QUOTA)
	}
	if ctx.Err() != nil || err != nil {
		return types.Err(types.E_INVARG)
	}
	// Toast takes WEXITSTATUS of the status, which is 0 for a program that a
	// signal ended (server.cc child_completed_signal).
	return types.Ok(execResult(max(0, state.ExitCode()), stdout.text.String(), stderr.text.String()))
}

// execOutput retains the encoded bytes of one binary output stream.
type execOutput struct {
	text     strings.Builder
	limit    int
	cancel   context.CancelFunc
	overflow bool
}

func (out *execOutput) Write(data []byte) (int, error) {
	for i, b := range data {
		encodeByte(&out.text, b)
		if out.limit > 0 && out.text.Len() > out.limit {
			out.overflow = true
			out.cancel()
			return i + 1, fmt.Errorf("exec output exceeds string limit")
		}
	}
	return len(data), nil
}

// collect reads pipe while the program runs. The function it returns, called
// after the program's exit, takes what the pipe still holds and closes it
// without waiting for other processes that have it open.
func (out *execOutput) collect(pipe *os.File) (finish func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(out, pipe)
	}()
	return func() {
		defer func() { _ = pipe.Close() }()
		if pipe.SetReadDeadline(time.Now()) != nil {
			// No deadlines on this system's pipes: give the reader a second.
			select {
			case <-done:
			case <-time.After(time.Second):
				_ = pipe.Close()
				<-done
			}
			return
		}
		<-done
		if !out.overflow && pipe.SetReadDeadline(time.Time{}) == nil {
			drainPipe(out, pipe)
		}
	}
}
