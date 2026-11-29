package compiler

import (
	"errors"
	"fmt"
	"strings"

	"github.com/MongooseMoo/barn/bytecode"
)

// Overflow errors of the one-byte local slot range. Either one makes the
// compiler lower the program again with uint16 local operands (lowerProgram).
var (
	errTooManyLocals      = errors.New("too many local variables (max 256)")
	errTooManyTemporaries = errors.New("too many local variables (max 256 including compiler temporaries)")
)

// slotCount is how many local slots the program's local operands can name:
// one byte's worth, or a uint16's in a wide-locals program.
func (c *lowerer) slotCount() int {
	if c.wideLocals {
		return bytecode.MaxWideLocals
	}
	return bytecode.MaxLocals
}

// canonicalIdentifier returns the semantic identity of a MOO identifier.
// Source spelling is retained on syntax nodes and in diagnostics; only name
// resolution uses this key.
func canonicalIdentifier(name string) string {
	return strings.ToUpper(name)
}

// declareVariable returns an existing source variable's slot or allocates one.
// If the variable count exceeds 256 (the maximum addressable by a single byte),
// sets c.err and returns 0 as a safe fallback index.
func (c *lowerer) declareVariable(name string) int {
	key := canonicalIdentifier(name)
	// Check if already exists in global variable table
	if idx, ok := c.variables[key]; ok {
		return idx
	}

	// Check overflow before adding
	idx := len(c.program.VarNames)
	if idx > c.slotCount()-1-len(c.internalVariables) {
		if c.err == nil {
			c.err = errTooManyLocals
		}
		return 0 // safe fallback; c.err will be checked at Compile boundary
	}

	// Add to global variable table
	displayName := name
	if _, isTypeName := builtinConstants[key]; isTypeName {
		displayName = key
	}
	c.program.VarNames = append(c.program.VarNames, displayName)
	c.variables[key] = idx
	c.program.BuiltinSlots.Set(strings.ToLower(key), idx)

	// Track max locals
	if idx+1 > c.program.NumLocals {
		c.program.NumLocals = idx + 1
	}

	return idx
}

// declareInternalVariable allocates a compiler-only local from the top of the
// local operand range (slotCount). Internal locals live outside VarNames and the
// source-variable lookup table, so no legal MOO identifier can alias or expose
// compiler bookkeeping. Repeated internal names intentionally reuse a slot
// when their lifetimes are known not to overlap.
func (c *lowerer) declareInternalVariable(name string) int {
	if idx, ok := c.internalVariables[name]; ok {
		if c.importLayout != nil {
			c.importLayout.localOwners[idx] = c.importLayout.currentNode()
		}
		return idx
	}

	idx := c.slotCount() - 1 - len(c.internalVariables)
	if idx < len(c.program.VarNames) {
		if c.err == nil {
			c.err = errTooManyTemporaries
		}
		return 0
	}

	c.internalVariables[name] = idx
	if c.importLayout != nil {
		c.importLayout.localOwners[idx] = c.importLayout.currentNode()
	}
	if idx+1 > c.program.NumLocals {
		c.program.NumLocals = idx + 1
	}
	return idx
}

// tempVar generates a unique temporary variable name
func (c *lowerer) tempVar(prefix string) string {
	c.tempCount++
	return fmt.Sprintf("__%s_%d__", prefix, c.tempCount)
}
