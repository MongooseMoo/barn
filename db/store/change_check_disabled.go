//go:build !changecheck

package store

type changeChecker struct{}

func (*changeChecker) record(*Change) {}

func (s *Store) startChangeCheck()   {}
func (s *Store) checkChangesLocked() {}
func (s *Store) checkChanges()       {}
