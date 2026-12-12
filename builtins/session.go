package builtins

import (
	"maps"

	"github.com/MongooseMoo/barn/coverage"
	"github.com/MongooseMoo/barn/task"
)

// Session owns the mutable process state and host capabilities used while
// executing builtins. Multiple sessions may share one dispatch Registry
// without sharing handles, cached options, protected flags, or connection
// state.
type Session struct {
	registry *Registry
	host     Host
	runtime  *sessionRuntime
}

// NewSession binds a shared dispatch registry to one mutable runtime
// session. Callers with no host capabilities must say so explicitly with
// NoHost.
func NewSession(registry *Registry, host Host) *Session {
	if registry == nil {
		panic("builtins: nil registry")
	}
	return &Session{
		registry: registry,
		host:     host,
		runtime:  newSessionRuntime(),
	}
}

// Registry returns the dispatch table shared by this session.
func (s *Session) Registry() *Registry {
	if s == nil {
		return nil
	}
	return s.registry
}

// Coverage returns the session's coverage_start() recordings.
func (s *Session) Coverage() *coverage.Registry {
	if s == nil {
		return nil
	}
	return &s.runtime.coverage
}

// Host returns a copy of the session's current host configuration.
func (s *Session) Host() Host {
	if s == nil {
		return NoHost()
	}
	return s.host
}

// ConfigureHost replaces the host capability bundle. Runtime owners call this
// during startup, before builtin execution begins.
func (s *Session) ConfigureHost(host Host) {
	s.host = host
}

// ReplayOptions identifies the immutable option and protection snapshots used
// during a capture attempt.
type ReplayOptions struct {
	options   *task.PendingServerOptions
	protected *protectedSet
}

func (s *Session) ReplayOptions() ReplayOptions {
	return ReplayOptions{s.runtime.serverOptions.Load(), s.runtime.protected.Load()}
}

func (r ReplayOptions) Snapshot() task.PendingServerOptions {
	options := defaultServerOptionsSnapshot()
	if r.options != nil {
		options = *r.options
	}
	if r.protected != nil {
		options.ProtectedBuiltins = maps.Clone(r.protected.byName)
	}
	return options
}

// RestoreReplayOptions seeds a private offline session before it executes.
func (s *Session) RestoreReplayOptions(options *task.PendingServerOptions) {
	s.applyServerOptionsSnapshot(options)
	if options != nil {
		s.applyProtectedBuiltins(maps.Clone(options.ProtectedBuiltins))
	} else {
		s.applyProtectedBuiltins(nil)
	}
}
