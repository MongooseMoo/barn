package command

import (
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

// InputEvent represents a line of input, or a disconnect, from a connection.
type InputEvent struct {
	ConnID         int64
	Player         types.ObjID
	Line           string
	IsProxyPrelude bool // Line holds the validated source IP, or empty for UNKNOWN
	IsOutOfBand    bool
	IsDisconnect   bool
	IsTimeout      bool
	UserHook       string
	Handler        types.ObjID
	Done           chan struct{}
	OnProcessed    func() // first slice completed, or event discarded
	Diagnostic     *metrics.Command
}

func (input InputEvent) Complete() {
	input.Diagnostic.FinishInput("discarded")
	if input.OnProcessed != nil {
		input.OnProcessed()
	}
	if input.Done != nil {
		close(input.Done)
	}
}
