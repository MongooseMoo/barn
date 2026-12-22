package vm

import (
	"sync/atomic"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/compiler"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/sourcekey"
	"github.com/MongooseMoo/barn/types"
)

// verbCallSite is what a verb call keeps in its program's call-site
// slot for its instruction. Programs are shared by every task running
// them, so it is made once per slot and never changed; the program it last
// compiled is swapped atomically as a whole. Keep two programs so an
// alternating pair of receivers does not allocate a new record per call.
//
// The verb lookup is the store's (dbstore.VerbCallSite): each transaction
// keeps its own record per site, so nothing per-transaction lives here. The
// program is reused only for the same compiler and the same content key as the
// verb being called, which is the compiler cache's own identity for it, so a
// code edit (committed, or staged by this very transaction) misses and
// compiles the new source.
type verbCallSite struct {
	lookup    *dbstore.VerbCallSite
	program   atomic.Pointer[siteProgram]
	alternate atomic.Pointer[siteProgram]
	waif      atomic.Pointer[string]
	leaf      atomic.Bool // a hint only, never a proof
}

func (site *verbCallSite) waifName(name string) string {
	if site == nil {
		return ":" + name
	}
	if cached := site.waif.Load(); cached != nil && (*cached)[1:] == name {
		return *cached
	}
	prefixed := ":" + name
	site.waif.Store(&prefixed)
	return prefixed
}

type siteProgram struct {
	compiler *compiler.Compiler
	key      sourcekey.Key
	program  *bytecode.Program
}

// callSiteAt returns the call site for an instruction's argument count, making it
// on first use, or nil when the program has no call-site table.
func callSiteAt(program *bytecode.Program, pc int) *verbCallSite {
	slot := program.CallSites.Slot(pc)
	if slot == nil {
		return nil
	}
	return callSiteIn(slot)
}

// callSiteIn returns the call site held in slot, making it on first use.
func callSiteIn(slot *atomic.Value) *verbCallSite {
	if slot == nil {
		return nil
	}
	if site, ok := slot.Load().(*verbCallSite); ok {
		return site
	}
	fresh := &verbCallSite{lookup: dbstore.NewVerbCallSite()}
	if slot.CompareAndSwap(nil, fresh) {
		return fresh
	}
	return slot.Load().(*verbCallSite)
}

// compile returns the program for code with content key key, from this site
// when it compiled the same source with the same compiler last, otherwise from
// the compiler, which this site then remembers.
func (site *verbCallSite) compile(c *compiler.Compiler, code []string, key sourcekey.Key) (*bytecode.Program, []compiler.Diagnostic) {
	if site == nil {
		return c.CompileMOOWithKey(code, key)
	}
	if p := site.cached(c, key); p != nil {
		return p, nil
	}
	program, diagnostics := c.CompileMOOWithKey(code, key)
	if len(diagnostics) == 0 && key.IsSet() {
		if old := site.program.Swap(&siteProgram{compiler: c, key: key, program: program}); old != nil {
			site.alternate.Store(old)
		}
	}
	return program, diagnostics
}

func (site *verbCallSite) cached(c *compiler.Compiler, key sourcekey.Key) *bytecode.Program {
	if key.IsSet() {
		if last := site.program.Load(); last != nil && last.compiler == c && last.key == key {
			return last.program
		}
		if other := site.alternate.Load(); other != nil && other.compiler == c && other.key == key {
			return other.program
		}
	}
	return nil
}

// markedProgram never compiles or adds reads. A speculative batch may
// abandon this result without having executed the call.
func (vm *VM) markedProgram(site *verbCallSite, id types.ObjID, name string, parent bool) (*bytecode.Program, types.ObjID) {
	if site != nil && vm.Context != nil && vm.Context.StoreTxn != nil {
		if key, def, ok := vm.Context.StoreTxn.MarkedCall(site.lookup, id, name, parent); ok {
			return site.cached(vm.Builtins.Registry().Compiler(), key), def
		}
	}
	return nil, types.ObjNothing
}
