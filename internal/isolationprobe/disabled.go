//go:build !elle

// Package isolationprobe contains instrumentation for the opt-in Elle build.
// Normal server builds compile its hooks away and cannot disable validation.
package isolationprobe

import "io"

const Enabled = false

func Fault(string) bool                     { return false }
func SetCommitExclusionPair(bool)           {}
func SetStaleCut(uint64)                    {}
func StaleCut() uint64                      { return 0 }
func ActiveFault() string                   { return "" }
func SetPause(func(string, []string))       {}
func Pause(string, ...string)               {}
func InstallCheckpointStop(io.Writer) error { return nil }
func Note(string)                           {}
func Fired(string)                          {}
func MarkFailed(any)                        {}
func Failed(any) bool                       { return false }
func Reset()                                {}
func Snapshot() map[string]uint64           { return map[string]uint64{} }
