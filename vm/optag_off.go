//go:build !opprofile

package vm

// opTagging is on only in builds with the opprofile tag (optag_on.go). With it
// off every use is dead code and the loop compiles as if it were not there.
const opTagging = false

type opTagger struct{}

func (*opTagger) begin()               {}
func (*opTagger) end()                 {}
func (*opTagger) set(*StackFrame, int) {}
