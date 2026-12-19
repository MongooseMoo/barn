//go:build tamago

package builtins

// sqliteSession is empty on bare metal, where no sqlite_* builtin exists.
type sqliteSession struct{}

func (s *sqliteSession) init()          {}
func (s *sqliteSession) close() []error { return nil }
