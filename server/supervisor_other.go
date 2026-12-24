//go:build !linux

package server

import (
	"errors"
	"net"
)

func supervised() bool                           { return false }
func cannotBeReplaced() string                   { return "" }
func startInside(program) (*net.UnixConn, error) { return nil, errors.ErrUnsupported }
func inheritedConn() (*net.UnixConn, error)      { return nil, nil }
func notifyReady() error                         { return nil }
func notifySuccessor(int) error                  { return nil }

// DetachIfAsked is for systemd.
func DetachIfAsked() {}
