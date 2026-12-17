package engine

import (
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// forkCounts splits the unfinished tasks into forks that have not started,
// counted by programmer, and the rest. TaskManager.unfinishedMu guards it.
type forkCounts struct {
	waiting map[types.ObjID]int
	others  map[*Task]struct{}
}

// forkMark is a waiting fork's entry in the counts, guarded like them.
type forkMark struct {
	programmer types.ObjID
	counted    bool
}

// place files an unfinished task by its present state. State.Mu is held.
func (f *forkCounts) place(t *Task) {
	waiting := t.WaitingForkLocked()
	if waiting && t.forkMark.counted && t.forkMark.programmer == t.Programmer {
		return
	}
	f.remove(t)
	if waiting {
		t.forkMark = forkMark{programmer: t.Programmer, counted: true}
		f.waiting[t.Programmer]++
		return
	}
	f.others[t] = struct{}{}
}

func (f *forkCounts) remove(t *Task) {
	delete(f.others, t)
	if !t.forkMark.counted {
		return
	}
	programmer := t.forkMark.programmer
	t.forkMark = forkMark{}
	if f.waiting[programmer]--; f.waiting[programmer] == 0 {
		delete(f.waiting, programmer)
	}
}

// count returns programmer's waiting forks and, only when the other tasks
// could bring it to limit, those.
func (f *forkCounts) count(mu *sync.Mutex, programmer types.ObjID, limit int) (int, []*Task) {
	mu.Lock()
	defer mu.Unlock()
	waiting := f.waiting[programmer]
	if waiting+len(f.others) < limit {
		return waiting, nil
	}
	others := make([]*Task, 0, len(f.others))
	for t := range f.others {
		others = append(others, t)
	}
	return waiting, others
}

// holds reports whether t is one of programmer's waiting forks.
func (f *forkCounts) holds(mu *sync.Mutex, t *Task, programmer types.ObjID) bool {
	mu.Lock()
	defer mu.Unlock()
	return t.forkMark.counted && t.forkMark.programmer == programmer
}
