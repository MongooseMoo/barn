package types

import "sync/atomic"

// CodeInstall identifies one installation of a verb's code: each code write
// makes a new one, and struct copies of the verb and the frames running it
// carry the same pointer. Barn's compiler shares one program among every verb
// with the same source, so the program cannot stand for the installation the
// way Toast's Program does. Replacing the code marks the old installation
// replaced, as Toast's db_set_verb_program sets coverage_obsolete on the old
// program (Mongoose fork src/execute.cc coverage_program_changed).
type CodeInstall struct {
	replaced atomic.Bool
}

// NewCodeInstall returns the identity of a fresh code write.
func NewCodeInstall() *CodeInstall { return new(CodeInstall) }

// MarkReplaced records that the verb's code was replaced. A nil install
// (code with no recorded installation) is left alone.
func (c *CodeInstall) MarkReplaced() {
	if c != nil {
		c.replaced.Store(true)
	}
}

// Replaced reports whether the code this installation names has been replaced.
func (c *CodeInstall) Replaced() bool { return c != nil && c.replaced.Load() }
