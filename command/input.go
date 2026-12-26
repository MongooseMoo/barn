package command

import (
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

// InputEvent represents a line of input, or a disconnect, from a connection.
type InputEvent struct {
	ConnID      int64
	Player      types.ObjID
	Line        string
	IsOutOfBand bool
	// IsBinary marks input read while the connection was binary (Toast
	// TASK_BINARY): no out-of-band dispatch and no "#$\"" unquoting.
	IsBinary bool
	AtFront  bool
	// Forced marks a force_input() line: Toast enqueues it without the
	// flush-command check (tasks.cc bf_force_input).
	Forced       bool
	IsDisconnect bool
	IsTimeout    bool
	UserHook     string
	Handler      types.ObjID
	// After, when set, holds a user hook until it is closed.
	After       <-chan struct{}
	Done        chan struct{}
	OnProcessed func() // first slice completed, held by hold-input, or event discarded
	OnRemoved   func() // left its queue for good, however
	// A transport reserves the original byte count before unquoting.
	ReleaseBytes  func(int)
	ReservedBytes int
	Diagnostic    *metrics.Command
}

func (input InputEvent) Complete() {
	input.Diagnostic.FinishInput("discarded")
	if input.ReleaseBytes != nil {
		input.ReleaseBytes(input.ReservedBytes)
	}
	if input.OnProcessed != nil {
		input.OnProcessed()
	}
	if input.OnRemoved != nil {
		input.OnRemoved()
	}
	if input.Done != nil {
		close(input.Done)
	}
}
