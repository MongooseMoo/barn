//go:build windows || tamago

package server

import "os"

// Windows cancellation is supplied by the command's interrupt context. Bare
// metal (tamago) has no signals at all.
func listenSignals() (<-chan os.Signal, func()) { return nil, func() {} }

func (s *Server) handleOSSignal(os.Signal) error { return nil }
