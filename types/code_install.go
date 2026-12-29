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
	// loadedVersion is the language version of the database the code was loaded
	// from, or 0 for code compiled in the current version.
	loadedVersion int
	// programBytes is the measured size of Toast's program, or 0 before the
	// first measurement.
	programBytes atomic.Int64
}

// NewCodeInstall returns the identity of a fresh code write.
func NewCodeInstall() *CodeInstall { return new(CodeInstall) }

// NewLoadedCodeInstall returns the identity of code loaded from a database of
// the given language version. Toast compiles such code in that version until
// set_verb_code replaces it (src/db_io.cc dbio_read_program).
func NewLoadedCodeInstall(languageVersion int) *CodeInstall {
	return &CodeInstall{loadedVersion: languageVersion}
}

// ProgramBytes returns what measure reports for this installation's language
// version, 0 meaning the current one. The code never changes, so a measured
// size is kept. Code with no recorded installation is measured every time.
func (c *CodeInstall) ProgramBytes(measure func(loadedVersion int) int) int {
	if c == nil {
		return measure(0)
	}
	if size := c.programBytes.Load(); size != 0 {
		return int(size)
	}
	size := measure(c.loadedVersion)
	c.programBytes.Store(int64(size))
	return size
}

// MarkReplaced records that the verb's code was replaced. A nil install
// (code with no recorded installation) is left alone.
func (c *CodeInstall) MarkReplaced() {
	if c != nil {
		c.replaced.Store(true)
	}
}

// Replaced reports whether the code this installation names has been replaced.
func (c *CodeInstall) Replaced() bool { return c != nil && c.replaced.Load() }
