package engine

import (
	"sync/atomic"

	"github.com/MongooseMoo/barn/bytecode"
)

// A collision evicts a prediction only. The transaction checks every
// publication independently, even when the entry program is a static leaf.
type readHints [1024]atomic.Uint64

const readStreak = 4

type readPrediction struct {
	slot *atomic.Uint64
	tag  uint64
	hint bool
}

func (h *readHints) predict(t *Task) readPrediction {
	program := t.Program
	var continuation uint64
	if machine := t.VM(); machine != nil {
		// A fork starts with an installed body and no t.Program. A
		// continuation starts in the saved frame. Keep its history apart
		// from the invoking verb and other resume sites. Only retryable
		// attempts consult these hints, and all publication guards apply.
		frame := machine.CurrentFrame()
		if frame == nil {
			return readPrediction{}
		}
		program = frame.Program
		continuation = uint64(frame.IP) + 1
	}
	if program == nil {
		return readPrediction{}
	}
	leaf := program.Flags&bytecode.ProgramLeafReadOnly != 0
	if t.VerbName == "" {
		return readPrediction{hint: leaf}
	}
	hash := uint64(t.VerbLoc) ^ 14695981039346656037 ^ continuation*1099511628211
	for i := 0; i < len(t.VerbName); i++ {
		hash = (hash ^ uint64(t.VerbName[i])) * 1099511628211
	}
	slot := &h[hash%uint64(len(h))]
	tag := (hash &^ 7) | 8
	current := slot.Load()
	return readPrediction{slot, tag, current == tag+readStreak || leaf && current&^7 != tag}
}

// After a wrong prediction, require a fresh streak even for static hints.
func (p readPrediction) record(free bool) {
	if p.slot == nil {
		return
	}
	if !free {
		p.slot.Store(p.tag)
		return
	}
	current := p.slot.Load()
	if current == p.tag+readStreak {
		return
	}
	next := p.tag + 1
	if current&^7 == p.tag {
		next = current + 1
	} else if p.hint {
		next = p.tag + readStreak
	}
	p.slot.CompareAndSwap(current, next)
}
