package builtins

import (
	"bufio"
	"io"
	"strings"
	"sync"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Match Barn's network input limit, including the line terminator for stdin.
const maxStdinLineBytes = 5 * 1024 * 1024

type stdinWaiter struct {
	task       *task.State
	generation uint64
}

// ProcessStdin owns suspended read_stdin() waiters and reads from the server's
// process stdin only while at least one task is waiting.
type ProcessStdin struct {
	reader *bufio.Reader

	mu      sync.Mutex
	waiters []stdinWaiter
	reading bool

	// The active reader owns the pending value. It may outlive that goroutine
	// if the task was killed while a line was in flight.
	pending    types.Value
	hasPending bool
}

func NewProcessStdin(input io.Reader) *ProcessStdin {
	return &ProcessStdin{reader: bufio.NewReader(input)}
}

func (p *ProcessStdin) ReadLineAsync(t *task.State) bool {
	if p == nil || p.reader == nil || t == nil {
		return false
	}

	waiter := stdinWaiter{task: t, generation: t.SuspendGeneration()}
	p.mu.Lock()
	p.waiters = append(p.waiters, waiter)
	if !p.reading {
		p.reading = true
		go p.readWaiters()
	}
	p.mu.Unlock()
	return true
}

func (p *ProcessStdin) nextWaiter() (stdinWaiter, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.waiters) == 0 {
		p.waiters = nil
		p.reading = false
		return stdinWaiter{}, false
	}
	waiter := p.waiters[0]
	p.waiters[0] = stdinWaiter{}
	p.waiters = p.waiters[1:]
	return waiter, true
}

func (p *ProcessStdin) readWaiters() {
	for {
		waiter, ok := p.nextWaiter()
		if !ok {
			return
		}
		if waiter.task.GetState() != task.TaskSuspended || waiter.task.SuspendGeneration() != waiter.generation {
			continue
		}
		if !p.hasPending {
			p.pending = readBoundedStdinValue(p.reader, maxStdinLineBytes)
			p.hasPending = true
		}
		if waiter.task.ResumeGeneration(waiter.generation, p.pending) {
			p.pending = types.None
			p.hasPending = false
		}
	}
}

// An overlong line is discarded through its delimiter. The next reader starts
// with the next line, without retaining the discarded line in memory.
func readBoundedStdinValue(reader *bufio.Reader, limit int) types.Value {
	var line strings.Builder
	overflow := false
	for {
		chunk, err := reader.ReadSlice('\n')
		if !overflow {
			if len(chunk) > limit-line.Len() {
				overflow = true
				line.Reset()
			} else {
				line.Write(chunk)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if overflow {
			return types.NewErr(types.E_INVARG)
		}
		return readStdinValue(line.String(), err)
	}
}

func readStdinValue(line string, err error) types.Value {
	if err != nil && line == "" {
		return types.NewErr(types.E_INVARG)
	}
	line = strings.ReplaceAll(line, "\n", "X")
	if strings.HasPrefix(line, "a") {
		return types.NewErr(types.E_NACC)
	}
	return types.NewStr(line)
}
