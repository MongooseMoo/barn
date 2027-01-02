package store

import (
	"fmt"
	"github.com/MongooseMoo/barn/types"
	"slices"
	"strings"
)

// matchVerbNameLowered reports whether search matches the MOO verb name
// pattern, where * marks the minimum abbreviation point: "co*nnect" matches
// "co", "con", ..., "connect". Additional asterisks are also skipped, and
// a trailing asterisk accepts any remaining suffix. Dispatch pre-lowers
// the search once and matches against Verb.lowerNames, keeping the per-alias
// hot loop free of ToLower allocations.
func matchVerbNameLowered(pattern, search string) bool {
	searchPos := 0
	canAbbreviate := false
	for patternPos := 0; patternPos < len(pattern); patternPos++ {
		if pattern[patternPos] == '*' {
			if patternPos == len(pattern)-1 {
				return true
			}
			canAbbreviate = true
			continue
		}
		if searchPos == len(search) {
			return canAbbreviate
		}
		if pattern[patternPos] != search[searchPos] {
			return false
		}
		searchPos++
	}
	return searchPos == len(search)
}

type VerbCandidate struct {
	Definer types.ObjID
	Verb    VerbView
}

// ResolvedVerb is an opaque reference to one verb definition in one version of
// an object's ordered verb list. It lets Store perform an exact live deletion or
// StoreTxn stage that exact current-list selection without a second name lookup
// that could select a different overlapping alias.
type ResolvedVerb struct {
	store       *Store
	objID       types.ObjID
	index       int
	listVersion uint64
}

func (s *Store) HasLocalVerb(objID types.ObjID, name string) bool {
	defer s.mu.lockReader().RUnlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return false
	}
	for _, verb := range obj.verbList {
		if len(verb.names) > 0 && verb.names[0] == name {
			return true
		}
	}
	return false
}

func (s *Store) HasVerbNameInAncestry(objID types.ObjID, name string) bool {
	defer s.mu.lockReader().RUnlock()

	visited := make(map[types.ObjID]bool)
	queue := []types.ObjID{objID}
	searchLower := types.FoldASCII(name)
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if visited[currentID] || currentID < 0 {
			continue
		}
		visited[currentID] = true

		obj := s.parentObjectLocked(currentID)
		if currentID == objID {
			obj = s.liveObjectLocked(currentID)
		}
		if !validLiveObject(obj) {
			continue
		}
		for _, verb := range obj.verbList {
			for _, alias := range verb.lowerNames {
				if matchVerbNameLowered(alias, searchLower) {
					return true
				}
			}
		}
		queue = append(queue, obj.parents...)
	}
	return false
}

func (s *Store) findVerbOnObjectLocked(objID types.ObjID, verbName string) (*Verb, error) {
	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return nil, fmt.Errorf("verb not found: %s", verbName)
	}

	// Definition-order scan (as StoreTxn.findVerbOnObject) so colliding
	// aliases resolve to the first-declared verb.
	searchLower := types.FoldASCII(verbName)
	for _, verb := range obj.verbList {
		// The whole names string from verbs() matches, as in findVerbOnObject.
		if verb.isNamesString(verbName) {
			return verb, nil
		}
		for _, alias := range verb.lowerNames {
			if matchVerbNameLowered(alias, searchLower) {
				return verb, nil
			}
		}
	}
	return nil, fmt.Errorf("verb not found: %s", verbName)
}

// AddVerb adds verb to objID at once, for code that runs outside a task.
func (s *Store) AddVerb(objID types.ObjID, verb Verb) (int, types.ErrorCode) {
	return s.DirectTxn().AddVerb(objID, verb)
}

func (s *Store) DeleteVerb(objID types.ObjID, name string) types.ErrorCode {
	s.mu.Lock()
	defer s.mu.Unlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return types.E_INVIND
	}

	// Toast resolves delete_verb against verbs DEFINED ON THIS OBJECT only
	// (bf_delete_verb -> find_described_verb -> db_find_defined_verb /
	// db_find_indexed_verb, which iterate o->verbdefs with no ancestry walk).
	// A verb that exists only on an ancestor yields a null handle -> E_VERBNF,
	// and the ancestor's verb is never touched. See src/verbs.cc:240 and
	// src/db_verbs.cc:670/701.
	verb, err := s.findVerbOnObjectLocked(objID, name)
	if err != nil || verb == nil {
		return types.E_VERBNF
	}
	for index, candidate := range obj.verbList {
		if candidate == verb {
			return s.deleteResolvedVerbLocked(ResolvedVerb{
				store:       s,
				objID:       objID,
				index:       index,
				listVersion: obj.verbVersion,
			})
		}
	}
	return types.E_VERBNF
}

func (s *Store) validateResolvedVerbLocked(resolved ResolvedVerb) types.ErrorCode {
	if resolved.store != s {
		return types.E_VERBNF
	}
	obj := s.liveObjectLocked(resolved.objID)
	if obj == nil {
		return types.E_INVIND
	}
	if obj.verbVersion != resolved.listVersion || resolved.index < 0 || resolved.index >= len(obj.verbList) {
		return types.E_VERBNF
	}
	return types.E_NONE
}

func (s *Store) deleteResolvedVerbLocked(resolved ResolvedVerb) types.ErrorCode {
	if errCode := s.validateResolvedVerbLocked(resolved); errCode != types.E_NONE {
		return errCode
	}

	obj := s.liveObjectLocked(resolved.objID)
	ts := s.bumpClockLocked()
	obj = s.republishForMutation(obj, ts)
	deleteVerbAtIndex(obj, resolved.index)
	stampObjectVerbs(obj, ts)
	s.noteVerbShapeChanged()
	return types.E_NONE
}

// deleteVerbAtIndex removes exactly the verb at index from a private object
// image. The caller owns obj exclusively and has already validated index.
func deleteVerbAtIndex(obj *Object, index int) {
	obj.verbList = slices.Delete(obj.verbList, index, index+1)
	obj.rebuildVerbIndex()
}

// SetVerbInfo changes the verb name defines on objID itself at once, for code
// that runs outside a task.
func (s *Store) SetVerbInfo(objID types.ObjID, name string, owner types.ObjID, perms VerbPerms, names []string) types.ErrorCode {
	return s.editDefinedVerb(objID, name, func(w *StoreTxn, index int) types.ErrorCode {
		return w.setVerbInfo(objID, index, owner, perms, slices.Clone(names), strings.Join(names, " "))
	})
}

// SetVerbArgs is SetVerbInfo for the argument specification.
func (s *Store) SetVerbArgs(objID types.ObjID, name string, argSpec VerbArgs) types.ErrorCode {
	return s.editDefinedVerb(objID, name, func(w *StoreTxn, index int) types.ErrorCode {
		return w.SetVerbArgs(objID, index, argSpec)
	})
}

func (s *Store) editDefinedVerb(objID types.ObjID, name string, edit func(w *StoreTxn, index int) types.ErrorCode) types.ErrorCode {
	return s.writeNow(func(w *StoreTxn) types.ErrorCode {
		if !validLiveObject(w.object(objID)) {
			return types.E_INVIND
		}
		_, index, err := w.findVerbOnObject(objID, name, -1)
		if err != nil {
			return types.E_VERBNF
		}
		return edit(w, index)
	})
}
