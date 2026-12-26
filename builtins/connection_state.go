package builtins

import (
	"maps"

	"github.com/MongooseMoo/barn/types"
)

// ConnectionOptionState returns the options that a connection has now, for
// RestoreConnectionOptions in another process.
func (r *Session) ConnectionOptionState(connectionID int64) map[string]types.Value {
	state := &r.runtime.connectionOptions
	state.mu.RLock()
	options := maps.Clone(state.byConnection[connectionID])
	state.mu.RUnlock()
	if options == nil {
		options = make(map[string]types.Value)
	}
	// The default flush command was fixed when the connection was accepted, and
	// a socket has to be told its keep-alive setting again.
	for _, name := range []string{"flush-command", "binary", "keep-alive"} {
		options[name], _ = r.getConnectionOption(connectionID, name)
	}
	return options
}

// RestoreConnectionOptions gives a connection the options of another.
func (r *Session) RestoreConnectionOptions(connectionID int64, options map[string]types.Value) {
	for name, value := range options {
		r.setConnectionOption(connectionID, nil, name, value)
	}
}
