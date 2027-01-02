package store

import (
	"fmt"
	"slices"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// verbKey names one verb in transaction read and write sets: the object and
// the verb's runtime id (Verb.id), which survives renames and code edits and
// is distinct for verbs that share names.
type verbKey struct {
	objID types.ObjID
	id    uint64
}

// verbWrite is what the transaction changes in one verb. Each part is set only
// if the transaction wrote it.
type verbWrite struct {
	added   bool // the transaction added the verb, so no published image has it
	hasCode bool
	code    []string
	install *types.CodeInstall
	info    *verbInfo
	args    *VerbArgs
}

// verbInfo is what set_verb_info sets.
type verbInfo struct {
	owner             types.ObjID
	perms             VerbPerms
	names, lowerNames []string
	namesString       string
}

// apply writes w into verb, which the caller owns. The caller rebuilds the
// object's verb index when w.info is set.
func (w *verbWrite) apply(verb *Verb) {
	if w.hasCode {
		verb.setCodeCopy(w.code)
		verb.install = w.install
	}
	if w.info != nil {
		verb.owner, verb.perms = w.info.owner, w.info.perms
		verb.names, verb.lowerNames, verb.namesString = w.info.names, w.info.lowerNames, w.info.namesString
	}
	if w.args != nil {
		verb.argSpec = *w.args
	}
}

// verbListEdit appends added to an object's verb list or, when added is nil,
// removes the verb at index, selected from the transaction's successively
// mutated private list. Commit replays the edits in order after validating the
// original verb-list generation, so two deletes at the same shifted index
// remove the same definitions the transaction observed without retargeting.
// The transaction's view and the published image hold the added node itself: a
// later change to it goes to a copy (ownVerbAt).
type verbListEdit struct {
	objID types.ObjID
	added *Verb
	index int
}

// apply edits the list; the caller then brings the object's verb index up to
// date.
func (e verbListEdit) apply(obj *Object) {
	if e.added == nil {
		obj.verbList = slices.Delete(obj.verbList, e.index, e.index+1)
		return
	}
	obj.verbList = append(obj.verbList, e.added)
}

// editVerbs returns the transaction's private copy of objID for a change that
// other tasks see as a new generation of its verb list.
func (tx *StoreTxn) editVerbs(objID types.ObjID) *Object {
	tx.invalidateResolveCaches()
	tx.privateVerbShape = true
	obj := tx.mutableFacets(objID, facetVerbs)
	obj.verbVersion++ // private generation: invalidates handles resolved before this edit
	tx.ensureStage().verbShape = true
	if tx.diag != nil {
		tx.resourceAccess(ConflictVerbScan, objID, "", true)
	}
	return obj
}

// AddVerb stages verb at the end of objID's own verb list and returns its
// 1-based position.
func (tx *StoreTxn) AddVerb(objID types.ObjID, verb Verb) (position int, errCode types.ErrorCode) {
	if tx.direct {
		errCode = tx.store.writeNow(func(w *StoreTxn) types.ErrorCode {
			position, errCode = w.AddVerb(objID, verb)
			return errCode
		})
		return position, errCode
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return 0, types.E_INVIND
	}
	tx.markVerbScan(objID, obj)
	tx.store.owners.note(verb.owner)
	added := cloneVerbForReadTxn(&verb)
	added.id = nextVerbID.Add(1)
	obj = tx.editVerbs(objID)
	edit := verbListEdit{objID: objID, added: added}
	edit.apply(obj)
	obj.extendVerbIndex()
	tx.staged.verbEdits = append(tx.staged.verbEdits, edit)
	lazySet(&tx.staged.verbWrites, verbKey{objID: objID, id: added.id}, verbWrite{added: true})
	return len(obj.verbList), types.E_NONE
}

// SetVerbInfo stages the owner, permissions and names of the verb at 0-based
// index in objID's own verb list. names keeps its spacing.
func (tx *StoreTxn) SetVerbInfo(objID types.ObjID, index int, owner types.ObjID, perms VerbPerms, names string) types.ErrorCode {
	names = strings.Clone(names)
	return tx.setVerbInfo(objID, index, owner, perms, verbAliases(names), names)
}

func (tx *StoreTxn) setVerbInfo(objID types.ObjID, index int, owner types.ObjID, perms VerbPerms, names []string, namesString string) types.ErrorCode {
	tx.store.owners.note(owner)
	return tx.stageVerbShape(objID, index, verbWrite{info: &verbInfo{
		owner: owner, perms: perms, names: names, lowerNames: loweredNames(names), namesString: namesString,
	}})
}

// SetVerbArgs stages the argument specification of the verb at 0-based index
// in objID's own verb list.
func (tx *StoreTxn) SetVerbArgs(objID types.ObjID, index int, argSpec VerbArgs) types.ErrorCode {
	return tx.stageVerbShape(objID, index, verbWrite{args: &argSpec})
}

func (tx *StoreTxn) stageVerbShape(objID types.ObjID, index int, change verbWrite) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.stageVerbShape(objID, index, change) })
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	tx.markVerbScan(objID, obj)
	if index < 0 || index >= len(obj.verbList) {
		return types.E_VERBNF
	}
	tx.markVerbRead(objID, obj.verbList[index])
	obj = tx.editVerbs(objID)
	verb := ownVerbAt(obj, index)
	change.apply(verb)
	if change.info != nil {
		obj.rebuildVerbIndex()
	}
	key := verbKey{objID: objID, id: verb.id}
	write := tx.staged.verbWrites[key]
	if change.info != nil {
		write.info = change.info
	}
	if change.args != nil {
		write.args = change.args
	}
	lazySet(&tx.staged.verbWrites, key, write)
	if tx.diag != nil && len(verb.names) > 0 {
		tx.resourceAccess(ConflictVerb, objID, verb.names[0], true)
	}
	return types.E_NONE
}

// DeleteResolvedVerb stages deletion of the exact verb selected from this
// transaction's current private view. Authority admission belongs to the
// caller's transaction-aware object rule; this method owns only exact identity
// and ordered-list staging. The resolution scan supplies the generation guard.
func (tx *StoreTxn) DeleteResolvedVerb(resolved ResolvedVerb) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.DeleteResolvedVerb(resolved) })
	}
	if _, errCode := tx.resolvedVerbObject(resolved); errCode != types.E_NONE {
		return errCode
	}
	obj := tx.editVerbs(resolved.objID)
	delete(tx.staged.verbWrites, verbKey{objID: resolved.objID, id: obj.verbList[resolved.index].id})
	edit := verbListEdit{objID: resolved.objID, index: resolved.index}
	edit.apply(obj)
	obj.rebuildVerbIndex()
	tx.staged.verbEdits = append(tx.staged.verbEdits, edit)
	return types.E_NONE
}

// resolvedVerbObject returns this transaction's view of the object resolved names,
// if the verb list it was resolved against is still the one in view.
func (tx *StoreTxn) resolvedVerbObject(resolved ResolvedVerb) (*Object, types.ErrorCode) {
	if tx == nil || tx.store == nil || resolved.store != tx.store {
		return nil, types.E_VERBNF
	}
	obj := tx.object(resolved.objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	if obj.verbVersion != resolved.listVersion || resolved.index < 0 || resolved.index >= len(obj.verbList) {
		return nil, types.E_VERBNF
	}
	return obj, types.E_NONE
}

// DeleteResolvedVerbAuthorized deletes the resolved verb if programmer may write
// its object. Identity is checked before authority, so a stale or missing
// descriptor keeps delete_verb's E_VERBNF-before-E_PERM precedence. On the
// direct transaction the check and the delete run under one store lock; a
// snapshot transaction's commit validates what the check read.
func (tx *StoreTxn) DeleteResolvedVerbAuthorized(resolved ResolvedVerb, programmer types.ObjID, isWizard bool) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode {
			return w.DeleteResolvedVerbAuthorized(resolved, programmer, isWizard)
		})
	}
	obj, errCode := tx.resolvedVerbObject(resolved)
	if errCode != types.E_NONE {
		return errCode
	}
	tx.markObjectScalarRead(resolved.objID, obj)
	if !ObjectAllows(obj.owner, obj.flags, programmer, isWizard, FlagWrite) {
		return types.E_PERM
	}
	return tx.DeleteResolvedVerb(resolved)
}

func (tx *StoreTxn) SetVerbCode(objID types.ObjID, name string, lines []string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetVerbCode(objID, name, lines) })
	}
	if !validLiveObject(tx.object(objID)) {
		return types.E_INVIND
	}
	// set_verb_code operates only on a verb DEFINED ON THIS OBJECT (Toast
	// bf_set_verb_code -> find_described_verb -> db_find_defined_verb;
	// src/verbs.cc:528). Inherited verb -> E_VERBNF, ancestor untouched.
	if _, _, err := tx.findVerbOnObject(objID, name, -1); err != nil {
		return types.E_VERBNF
	}
	// stageVerbCode changes the verb in the txn-private copy. Privatize the object
	// and re-resolve: findVerbOnObject reads through tx.object, so the re-resolve
	// returns the copy and the verb's index in it.
	tx.mutableFacets(objID, facetVerbs)
	obj, index, err := tx.findVerbOnObject(objID, name, -1)
	if err != nil {
		return types.E_VERBNF
	}
	tx.stageVerbCode(objID, obj, index, lines)
	return types.E_NONE
}

func (tx *StoreTxn) SetVerbCodeByIndex(objID types.ObjID, index int, lines []string) types.ErrorCode {
	if tx.direct {
		return tx.store.writeNow(func(w *StoreTxn) types.ErrorCode { return w.SetVerbCodeByIndex(objID, index, lines) })
	}
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return types.E_INVIND
	}
	if index < 0 {
		return types.E_RANGE
	}
	tx.markVerbScan(objID, obj)
	if index >= len(obj.verbList) {
		return types.E_RANGE
	}
	tx.markVerbRead(objID, obj.verbList[index])
	obj = tx.mutableFacetsOf(objID, obj, facetVerbs)
	tx.stageVerbCode(objID, obj, index, lines)
	return types.E_NONE
}

// stageVerbCode sets the code of the verb at index in obj, the txn's private
// copy of objID, and stages the write. The private copy may share the node with
// a published image, so the node is replaced by its own copy first.
func (tx *StoreTxn) stageVerbCode(objID types.ObjID, obj *Object, index int, lines []string) {
	tx.invalidateVerbAndWriteCaches()
	verb := ownVerbAt(obj, index)
	// Toast's db_set_verb_program marks the program it replaces for line
	// coverage at once, for the writing task's own activations too.
	verb.install.MarkReplaced()
	verb.setCodeCopy(lines)
	if tx.diag != nil && len(verb.names) > 0 {
		tx.resourceAccess(ConflictVerb, objID, verb.names[0], true)
		tx.resourceAccess(ConflictVerbScan, objID, "", true)
	}
	key := verbKey{objID: objID, id: verb.id}
	write := tx.ensureStage().verbWrites[key]
	write.hasCode, write.code, write.install = true, append([]string(nil), lines...), verb.install
	lazySet(&tx.staged.verbWrites, key, write)
}

func (tx *StoreTxn) FindVerb(objID types.ObjID, verbName string) (VerbView, types.ObjID, error) {
	verb, definer, err := tx.findVerb(objID, verbName, false)
	if err != nil {
		return VerbView{}, definer, err
	}
	return verb.View(), definer, nil
}

// FindCallableVerb resolves a verb for call dispatch (obj:verb(...)), so a
// same-named verb without execute permission does not shadow an executable verb
// further up the ancestry chain — the walk treats it as a non-match and keeps
// searching. ToastStunt's verb-call dispatch behaves this way: a subclass can
// define a private, non-executable verb of a given name without breaking calls
// that resolve through it to a public, executable verb defined higher up.
func (tx *StoreTxn) FindCallableVerb(objID types.ObjID, verbName string) (VerbView, types.ObjID, error) {
	verb, definer, err := tx.findVerb(objID, verbName, true)
	if err != nil {
		return VerbView{}, definer, err
	}
	return verb.View(), definer, nil
}

// FindCallableVerbNames is FindCallableVerb for a caller that needs only the
// verb's names string and its definer.
func (tx *StoreTxn) FindCallableVerbNames(objID types.ObjID, verbName string) (string, types.ObjID, error) {
	verb, definer, err := tx.findVerb(objID, verbName, true)
	if err != nil {
		return "", definer, err
	}
	return verb.NamesString(), definer, nil
}

func (tx *StoreTxn) findVerb(objID types.ObjID, verbName string, requireExecute bool) (*Verb, types.ObjID, error) {
	return tx.findVerbByKey(verbResolveKey{objID: objID, name: verbName, requireExecute: requireExecute})
}

func (tx *StoreTxn) findVerbByKey(key verbResolveKey) (*Verb, types.ObjID, error) {
	cacheable := tx.verbMemoActive(key)
	entry := tx.verbResolve[key]
	if entry.walk != nil && tx.verbStepsCurrent(entry.walk.steps) {
		tx.replayVerbSteps(entry.walk.steps)
		if entry.verb == nil {
			return nil, types.ObjNothing, entry.walk.err
		}
		// The read mark on the resolved verb is part of the read set the
		// original walk produced and must be re-registered on every hit.
		tx.markVerbRead(entry.definer, entry.verb)
		return entry.verb, entry.definer, nil
	}

	if cacheable {
		if verb, definer, _, err, hit := tx.lookupVerbDispatchMemo(key, entry); hit {
			return verb, definer, err
		}
	}
	return tx.resolveVerbByWalk(key, cacheable)
}

// verbNotFoundError is a failed verb lookup's error. Its message is built
// only when read: most callers keep just the failure.
type verbNotFoundError string

func (e verbNotFoundError) Error() string { return "verb not found: " + string(e) }

// resolveVerbByWalk is findVerb past its memos: it walks the ancestry, then
// records the walk for this txn and, when cacheable, for the store.
func (tx *StoreTxn) resolveVerbByWalk(key verbResolveKey, cacheable bool) (*Verb, types.ObjID, error) {
	verb, definer, steps := tx.walkVerb(key)
	var err error
	if verb == nil {
		definer = types.ObjNothing
		err = verbNotFoundError(key.name)
	}
	tx.storeVerbResolve(key, steps, verb, definer, err)
	if cacheable {
		tx.storeVerbDispatchMemo(key, verb, definer, steps, err)
	}
	return verb, definer, err
}

// pushVerbParents puts the first parent on top of the stack, so its ancestry
// is searched before the next parent.
func pushVerbParents(stack, parents []types.ObjID) []types.ObjID {
	for i := len(parents) - 1; i >= 0; i-- {
		stack = append(stack, parents[i])
	}
	return stack
}

// walkVerb is the depth-first ancestry search behind findVerb. It returns the
// resolved verb (nil when not found), its definer, and the ordered record of
// visits the memo needs to reproduce the same read set.
func (tx *StoreTxn) walkVerb(key verbResolveKey) (*Verb, types.ObjID, []verbWalkStep) {
	var sc *verbScratch
	if tx.direct {
		sc = directVerbScratch.Get().(*verbScratch)
		defer directVerbScratch.Put(sc)
	} else {
		sc = &tx.walkScratch().verb
		if sc.inUse {
			sc = &verbScratch{}
		}
	}
	sc.inUse = true
	sc.visited.reset()
	sc.steps = sc.steps[:0]
	stack := sc.stack[:0]
	if key.parentOnly {
		// Read the definer's parent list without matching its own verbs.
		root := tx.object(key.objID)
		valid := validLiveObject(root)
		sc.steps = append(sc.steps, verbWalkStep{id: key.objID, obj: root, scanned: valid})
		if valid {
			tx.markVerbScan(key.objID, root)
			stack = pushVerbParents(stack, root.parents)
		} else {
			tx.markResolutionAbsence(key.objID, root)
		}
	} else {
		stack = append(stack, key.objID)
	}

	searchLower := types.FoldASCII(key.name)

	var found *Verb
	definer := types.ObjNothing

	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		if !sc.visited.add(current) {
			continue
		}

		// Get object (skip if invalid). tx.object resolves both numbered and
		// anonymous objects, so a verb call dispatched on an anonymous value
		// (a:verb()) finds the anonymous entry node, then walks its numbered parents.
		obj := tx.object(current)
		if !validLiveObject(obj) {
			tx.markResolutionAbsence(current, obj)
			sc.steps = append(sc.steps, verbWalkStep{id: current, obj: obj})
			continue
		}
		sc.steps = append(sc.steps, verbWalkStep{id: current, obj: obj, scanned: true})
		tx.markVerbScan(current, obj)
		if verb := obj.findVerbByAlias(searchLower, key.requireExecute); verb != nil {
			found, definer = verb, current
			break
		}
		stack = pushVerbParents(stack, obj.parents)
	}

	sc.stack = stack[:0]
	sc.inUse = false
	if found != nil {
		tx.markVerbRead(definer, found)
	}
	if tx.direct {
		return found, definer, nil
	}
	return found, definer, sc.steps
}

// VerbSearch records what FindVerbInAncestry searches read, so that another
// transaction can tell whether they would find the same verb in it.
type VerbSearch struct {
	steps   []verbSearchStep
	definer types.ObjID
	index   int // position in definer's verb list
}

// verbSearchStep is an object a search visited. A search depends on the
// object's verb list and parents, and verbVersion moves when either changes.
type verbSearchStep struct {
	id      types.ObjID
	version uint64 // absentObjectRead when there was no valid object
}

func (search *VerbSearch) visit(id types.ObjID, version uint64) {
	if search == nil {
		return
	}
	if search.steps == nil {
		search.steps = make([]verbSearchStep, 0, 16)
	}
	search.steps = append(search.steps, verbSearchStep{id: id, version: version})
}

// Repeats reports whether search finds the same verb in tx. If it does, tx
// depends on everything the search read, as if it had searched itself. If not,
// tx depends on nothing new.
func (tx *StoreTxn) Repeats(search *VerbSearch) bool {
	for _, step := range search.steps {
		version := absentObjectRead
		if obj := tx.object(step.id); validLiveObject(obj) {
			version = obj.verbVersion
		}
		if version != step.version {
			return false
		}
	}
	for _, step := range search.steps {
		if obj := tx.object(step.id); step.version == absentObjectRead {
			tx.markResolutionAbsence(step.id, obj)
		} else {
			tx.markVerbScan(step.id, obj)
		}
	}
	tx.markVerbRead(search.definer, tx.object(search.definer).verbList[search.index])
	return true
}

// FindVerbInAncestry returns the first verb match accepts, searching objID and
// then its ancestors depth-first in parent-list order. It checks each object's
// verbs in definition order. The transaction depends on every verb list and
// parent list the search visits. A search that is not nil records the visits;
// consecutive calls can share one until a verb is found.
func (tx *StoreTxn) FindVerbInAncestry(objID types.ObjID, search *VerbSearch, match func(VerbView) bool) (VerbCandidate, bool) {
	var visitedBuf, stackBuf [8]types.ObjID
	visited := visitedBuf[:0]
	stack := append(stackBuf[:0], objID)
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		if current < 0 || slices.Contains(visited, current) {
			continue
		}
		visited = append(visited, current)

		obj := tx.object(current)
		if !validLiveObject(obj) {
			tx.markResolutionAbsence(current, obj)
			search.visit(current, absentObjectRead)
			continue
		}
		tx.markVerbScan(current, obj)
		search.visit(current, obj.verbVersion)
		for index, verb := range obj.verbList {
			if view := verb.View(); match(view) {
				tx.markVerbRead(current, verb)
				if search != nil {
					search.definer, search.index = current, index
				}
				return VerbCandidate{Definer: current, Verb: view}, true
			}
		}
		stack = pushVerbParents(stack, obj.parents)
	}
	return VerbCandidate{}, false
}

// FindVerbOnObject finds a verb by name on objID itself only, WITHOUT searching
// the inheritance chain. The verb-metadata builtins (verb_info, verb_args,
// verb_code) inspect only an object's own verbs: ToastStunt returns E_VERBNF
// when the name resolves only to an inherited verb. Matching honors aliases and
// the `*` wildcard, exactly like FindVerb but limited to this one object.
func (tx *StoreTxn) FindVerbOnObject(objID types.ObjID, verbName string) (VerbView, error) {
	verb, _, err := tx.FindDefinedVerb(objID, verbName, -1)
	return verb, err
}

// FindDefinedVerb finds the first own verb matching the name or numericIndex.
// Pass -1 to match only by name. The returned index identifies the matched verb.
func (tx *StoreTxn) FindDefinedVerb(objID types.ObjID, verbName string, numericIndex int) (VerbView, int, error) {
	obj, index, err := tx.findVerbOnObject(objID, verbName, numericIndex)
	if err != nil {
		return VerbView{}, -1, err
	}
	return obj.verbList[index].View(), index, nil
}

// ResolveVerbOnObject resolves verbName against the transaction's current
// object view and returns an opaque reference for exact staged deletion.
func (tx *StoreTxn) ResolveVerbOnObject(objID types.ObjID, verbName string) (ResolvedVerb, error) {
	return tx.ResolveDefinedVerb(objID, verbName, -1)
}

// ResolveDefinedVerb resolves the first own verb matching the name or
// numericIndex for an exact staged deletion. Pass -1 to match only by name.
func (tx *StoreTxn) ResolveDefinedVerb(objID types.ObjID, verbName string, numericIndex int) (ResolvedVerb, error) {
	obj, index, err := tx.findVerbOnObject(objID, verbName, numericIndex)
	if err != nil {
		return ResolvedVerb{}, err
	}
	return ResolvedVerb{store: tx.store, objID: objID, index: index, listVersion: obj.verbVersion}, nil
}

// findVerbOnObject returns the view of objID it searched and the index of the
// first verb, in definition order, whose index, name or alias matches.
func (tx *StoreTxn) findVerbOnObject(objID types.ObjID, verbName string, numericIndex int) (*Object, int, error) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, -1, fmt.Errorf("verb not found: %s", verbName)
	}
	tx.markVerbScan(objID, obj)
	searchLower := types.FoldASCII(verbName)
	for index, verb := range obj.verbList {
		// Toast verbcasecmp begins with a pointer check, so the names string
		// verbs() returned for this verb matches it even when it holds several
		// names or a "*", while a typed literal with the same text does not.
		if index == numericIndex || verb.isNamesString(verbName) {
			tx.markVerbRead(objID, verb)
			return obj, index, nil
		}
		for _, alias := range verb.lowerNames {
			if matchVerbNameLowered(alias, searchLower) {
				tx.markVerbRead(objID, verb)
				return obj, index, nil
			}
		}
	}
	return nil, -1, fmt.Errorf("verb not found: %s", verbName)
}

func (tx *StoreTxn) VerbNames(objID types.ObjID) ([]string, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return nil, types.E_INVIND
	}
	tx.markVerbScan(objID, obj)

	names := make([]string, 0, len(obj.verbList))
	for _, verb := range obj.verbList {
		names = append(names, verb.NamesString())
	}
	return names, types.E_NONE
}

// ReadableVerbs returns the receiver's ordered own verb names.
func (tx *StoreTxn) ReadableVerbs(objID, programmer types.ObjID, wizard bool) (types.Value, types.ErrorCode) {
	obj, ec := tx.readableObject(objID, programmer, wizard)
	if ec != types.E_NONE {
		return types.None, ec
	}
	tx.markVerbScan(objID, obj)
	switch len(obj.verbList) {
	case 0:
		return types.NewEmptyList(), types.E_NONE
	case 1:
		// One allocation holds the header and the element.
		return types.NewSingletonList(types.NewStr(obj.verbList[0].NamesString())), types.E_NONE
	}
	values := make([]types.Value, len(obj.verbList))
	for i, verb := range obj.verbList {
		values[i] = types.NewStr(verb.NamesString())
	}
	return types.NewList(values), types.E_NONE
}

func (tx *StoreTxn) VerbByIndex(objID types.ObjID, index int) (VerbView, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return VerbView{}, types.E_INVIND
	}
	if index < 0 {
		return VerbView{}, types.E_RANGE
	}
	tx.markVerbScan(objID, obj)
	if index >= len(obj.verbList) {
		return VerbView{}, types.E_RANGE
	}
	verb := obj.verbList[index]
	tx.markVerbRead(objID, verb)
	return verb.View(), types.E_NONE
}

// ResolveVerbByIndex resolves an index against the transaction's current object
// view and returns an opaque reference for exact staged deletion.
func (tx *StoreTxn) ResolveVerbByIndex(objID types.ObjID, index int) (ResolvedVerb, types.ErrorCode) {
	obj := tx.object(objID)
	if !validLiveObject(obj) {
		return ResolvedVerb{}, types.E_INVIND
	}
	if index < 0 {
		return ResolvedVerb{}, types.E_RANGE
	}
	tx.markVerbScan(objID, obj)
	if index >= len(obj.verbList) {
		return ResolvedVerb{}, types.E_RANGE
	}
	verb := obj.verbList[index]
	tx.markVerbRead(objID, verb)
	return ResolvedVerb{store: tx.store, objID: objID, index: index, listVersion: obj.verbVersion}, types.E_NONE
}

// FindParentVerb resolves the verb pass() delegates to: the same-named verb on an
// ancestor of verbLoc, found by the same skip-non-executable-and-continue walk as
// call dispatch (FindCallableVerb). ToastStunt's pass() calls the same
// db_find_callable_verb lookup obj:verb() dispatch uses.
func (tx *StoreTxn) FindParentVerb(verbLoc types.ObjID, verbName string) (VerbView, types.ObjID, error) {
	return tx.FindParentVerbAt(nil, verbLoc, verbName)
}

// FindParentVerbAt resolves pass() using the caller's optional call site.
func (tx *StoreTxn) FindParentVerbAt(site *VerbCallSite, verbLoc types.ObjID, verbName string) (VerbView, types.ObjID, error) {
	key := verbResolveKey{objID: verbLoc, name: verbName, requireExecute: true, parentOnly: true}
	verb, definer, err := tx.findVerbAt(site, key)
	if err != nil {
		return VerbView{}, definer, err
	}
	return verb.View(), definer, nil
}
