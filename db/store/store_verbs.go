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
	s.mu.RLock()
	defer s.mu.RUnlock()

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
	s.mu.RLock()
	defer s.mu.RUnlock()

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

// FindVerbInAncestry returns the first verb match accepts, searching objID and
// then its ancestors depth-first in parent-list order. It checks each object's
// verbs in definition order. match runs under the store's read lock and must not
// call the store.
func (s *Store) FindVerbInAncestry(objID types.ObjID, match func(VerbView) bool) (VerbCandidate, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var visitedBuf, stackBuf [8]types.ObjID
	visited := visitedBuf[:0]
	stack := append(stackBuf[:0], objID)
	for len(stack) > 0 {
		last := len(stack) - 1
		currentID := stack[last]
		stack = stack[:last]
		if currentID < 0 || slices.Contains(visited, currentID) {
			continue
		}
		visited = append(visited, currentID)

		obj := s.parentObjectLocked(currentID)
		if currentID == objID {
			obj = s.liveObjectLocked(currentID)
		}
		if !validLiveObject(obj) {
			continue
		}
		for _, verb := range obj.verbList {
			if view := verb.View(); match(view) {
				return VerbCandidate{Definer: currentID, Verb: view}, true
			}
		}
		stack = pushVerbParents(stack, obj.parents)
	}
	return VerbCandidate{}, false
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

func (s *Store) AddVerb(objID types.ObjID, verb Verb) (int, types.ErrorCode) {
	s.mu.Lock()
	defer s.mu.Unlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return 0, types.E_INVIND
	}
	ts := s.bumpClockLocked()
	obj = s.republishForMutation(obj, ts)
	verbPtr := cloneVerbForReadTxn(&verb)
	verbPtr.id = nextVerbID.Add(1)
	stampVerb(verbPtr, ts)
	obj.verbList = append(obj.verbList, verbPtr)
	obj.rebuildVerbIndex()
	stampObjectVerbs(obj, ts)
	s.noteVerbShapeChanged()
	return len(obj.verbList), types.E_NONE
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

// definedVerbLocked returns the verb defined on objID itself that name matches,
// or nil.
func (s *Store) definedVerbLocked(objID types.ObjID, name string) *Verb {
	verb, err := s.findVerbOnObjectLocked(objID, name)
	if err != nil {
		return nil
	}
	return verb
}

// indexedVerbLocked returns the verb at 0-based index in objID's own verb list,
// or nil (Toast db_find_indexed_verb, src/db_verbs.cc:701-721).
func (s *Store) indexedVerbLocked(objID types.ObjID, index int) *Verb {
	obj := s.liveObjectLocked(objID)
	if obj == nil || index < 0 || index >= len(obj.verbList) {
		return nil
	}
	return obj.verbList[index]
}

func (s *Store) SetVerbInfo(objID types.ObjID, name string, owner types.ObjID, perms VerbPerms, names []string) types.ErrorCode {
	return s.setVerbInfo(objID, func() *Verb { return s.definedVerbLocked(objID, name) }, owner, perms, names, strings.Join(names, " "))
}

// SetVerbInfoByIndex is SetVerbInfo for the verb at 0-based index in objID's
// own verb list (an INT verb descriptor).
func (s *Store) SetVerbInfoByIndex(objID types.ObjID, index int, owner types.ObjID, perms VerbPerms, names []string) types.ErrorCode {
	return s.setVerbInfo(objID, func() *Verb { return s.indexedVerbLocked(objID, index) }, owner, perms, names, strings.Join(names, " "))
}

// SetVerbInfoWithNamesString changes a verb's metadata, preserving name spacing.
func (s *Store) SetVerbInfoWithNamesString(objID types.ObjID, name string, owner types.ObjID, perms VerbPerms, names string) types.ErrorCode {
	names = strings.Clone(names)
	return s.setVerbInfo(objID, func() *Verb { return s.definedVerbLocked(objID, name) }, owner, perms, verbAliases(names), names)
}

// SetVerbInfoByIndexWithNamesString preserves spacing for an indexed verb.
func (s *Store) SetVerbInfoByIndexWithNamesString(objID types.ObjID, index int, owner types.ObjID, perms VerbPerms, names string) types.ErrorCode {
	names = strings.Clone(names)
	return s.setVerbInfo(objID, func() *Verb { return s.indexedVerbLocked(objID, index) }, owner, perms, verbAliases(names), names)
}

func (s *Store) setVerbInfo(objID types.ObjID, find func() *Verb, owner types.ObjID, perms VerbPerms, names []string, namesString string) types.ErrorCode {
	s.mu.Lock()
	defer s.mu.Unlock()

	obj := s.liveObjectLocked(objID)
	if obj == nil {
		return types.E_INVIND
	}
	// set_verb_info operates only on a verb DEFINED ON THIS OBJECT, never on an
	// inherited one (Toast bf_set_verb_info -> find_described_verb ->
	// db_find_defined_verb; src/verbs.cc:346, src/db_verbs.cc:670). An inherited
	// verb -> E_VERBNF, leaving the ancestor's verb unchanged.
	if find() == nil {
		return types.E_VERBNF
	}

	ts := s.bumpClockLocked()
	obj = s.republishForMutation(obj, ts)
	// Re-resolve verb from the fresh image so we edit the republished node, not the
	// old (now-immutable) one.
	verb := find()
	if verb == nil {
		return types.E_VERBNF
	}
	verb.owner = owner
	verb.perms = perms
	verb.names = append([]string(nil), names...)
	verb.lowerNames = loweredNames(verb.names)
	verb.namesString = namesString
	obj.rebuildVerbIndex()
	stampVerb(verb, ts)
	stampObjectVerbs(obj, ts)
	s.noteVerbShapeChanged()
	return types.E_NONE
}

func (s *Store) SetVerbArgs(objID types.ObjID, name string, argSpec VerbArgs) types.ErrorCode {
	return s.setVerbArgs(objID, func() *Verb { return s.definedVerbLocked(objID, name) }, argSpec)
}

// SetVerbArgsByIndex is SetVerbArgs for the verb at 0-based index in objID's
// own verb list (an INT verb descriptor).
func (s *Store) SetVerbArgsByIndex(objID types.ObjID, index int, argSpec VerbArgs) types.ErrorCode {
	return s.setVerbArgs(objID, func() *Verb { return s.indexedVerbLocked(objID, index) }, argSpec)
}

func (s *Store) setVerbArgs(objID types.ObjID, find func() *Verb, argSpec VerbArgs) types.ErrorCode {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.liveObjectLocked(objID) == nil {
		return types.E_INVIND
	}
	// set_verb_args operates only on a verb DEFINED ON THIS OBJECT (Toast
	// bf_set_verb_args -> find_described_verb -> db_find_defined_verb;
	// src/verbs.cc:444). Inherited verb -> E_VERBNF, ancestor untouched.
	verb := find()
	if verb == nil {
		return types.E_VERBNF
	}
	old := s.load(objID)
	ts := s.bumpClockLocked()
	if old != nil && !old.anonymous {
		fresh, selected := buildImageForVerbArgs(old, verb)
		// Match republishForMutation's numbered-object publication/history/prune
		// ordering. The exclusive lock excludes decentralized publishers.
		s.publishLocked(old.id, fresh)
		s.recordNumberedHistory(old, ts)
		s.pruneObjectHistory(old.id, s.historyFloor())
		verb = selected // never mutate the resolved node from the old image
	} else {
		// Keep the existing anonymous/out-of-band behavior unchanged.
		s.republishForMutation(old, ts)
		if verb = find(); verb == nil {
			return types.E_VERBNF
		}
	}
	verb.argSpec = argSpec
	stampVerb(verb, ts)
	stampObjectVerbs(s.load(objID), ts)
	s.noteVerbShapeChanged()
	return types.E_NONE
}
