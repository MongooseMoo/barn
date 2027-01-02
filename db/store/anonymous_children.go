package store

import "github.com/MongooseMoo/barn/types"

// anonymousChildSet shares immutable membership roots between relationship
// images. No mutation can change an older reader's enumeration.
type anonymousChildSet struct {
	entries types.Value
}

func (s anonymousChildSet) len() int {
	return s.entries.Len()
}

func (s *anonymousChildSet) add(id types.ObjID) {
	if s.len() == 0 {
		s.entries = types.NewEmptyMap()
	}
	s.entries = s.entries.MapSet(types.NewInt(int64(id)), types.NewInt(0))
}

func (s *anonymousChildSet) remove(id types.ObjID) {
	if s.len() != 0 {
		s.entries = s.entries.MapDelete(types.NewInt(int64(id)))
	}
}

func (s *anonymousChildSet) edit(d contentsDelta) {
	if d.add {
		s.add(d.id)
	} else {
		s.remove(d.id)
	}
}

func (s anonymousChildSet) ids() []types.ObjID {
	if s.len() == 0 {
		return nil
	}
	ids := make([]types.ObjID, 0, s.len())
	s.entries.VisitMapKeysInInsertionOrder(func(key types.Value) {
		ids = append(ids, types.ObjID(key.Int()))
	})
	return ids
}

func (s *anonymousChildSet) replace(oldID, newID types.ObjID) bool {
	if s.len() == 0 {
		return false
	}
	if _, exists := s.entries.MapGet(types.NewInt(int64(oldID))); !exists {
		return false
	}
	ids := s.ids()
	*s = anonymousChildSet{}
	for _, id := range ids {
		if id == oldID {
			id = newID
		}
		s.add(id)
	}
	return true
}
