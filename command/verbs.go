package command

import (
	"strings"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/preposition"
	"github.com/MongooseMoo/barn/types"
)

// VerbMatch is the result of verb lookup
type VerbMatch struct {
	Verb    dbstore.VerbView
	This    types.ObjID // Object the verb is called on ('this' in MOO)
	VerbLoc types.ObjID // Object where verb is defined (for traceback)
	// Resolve repeats the search in a transaction. The task calls it at the
	// start of every attempt, so it runs the verb its own transaction sees. It
	// returns false when the verb is gone. A nil Resolve keeps this match.
	Resolve func(*dbstore.StoreTxn) (VerbMatch, bool)
}

// verbNameMatches compares an alias with the already lowercased command.
// Supports case-insensitive matching and wildcard (*) for abbreviation
// In MOO, "eval*-d" means "eval" is required, "-d" is optional
// So "eval", "eval-", and "eval-d" all match "eval*-d"
func verbNameMatches(verbName, searchLower string) bool {
	// Preserve strings.ToLower semantics for non-ASCII aliases.
	for i := 0; i < len(verbName); i++ {
		if verbName[i] >= 128 {
			verbName = strings.ToLower(verbName)
			break
		}
	}

	// Check for wildcard in verb name
	starIdx := strings.IndexByte(verbName, '*')
	if starIdx == -1 {
		// No wildcard - exact match required
		return types.EqualFoldASCII(verbName, searchLower)
	}

	// Has wildcard - split into required prefix and optional suffix
	prefix := verbName[:starIdx]
	suffix := verbName[starIdx+1:] // Part after *

	// Search name must start with the prefix
	if len(searchLower) < len(prefix) || !types.EqualFoldASCII(searchLower[:len(prefix)], prefix) {
		return false
	}

	// The remainder (after prefix) must match the beginning of the suffix
	remainder := searchLower[len(prefix):]

	// Pattern like "l*" means any continuation after the prefix.
	if suffix == "" {
		return true
	}

	// If no remainder, that's fine (abbreviation used)
	if len(remainder) == 0 {
		return true
	}

	// Otherwise, remainder must be a prefix of the suffix
	return len(suffix) >= len(remainder) && types.EqualFoldASCII(suffix[:len(remainder)], remainder)
}

// argspecMatches checks if an argument specification matches
// spec is "this", "none", or "any"
func argspecMatches(spec string, objID types.ObjID, this types.ObjID) bool {
	switch spec {
	case "none", "NONE":
		return objID == types.ObjNothing
	case "any", "ANY":
		return true
	case "this", "THIS":
		return objID == this
	}
	switch strings.ToLower(spec) {
	case "none":
		return objID == types.ObjNothing
	case "this":
		return objID == this
	}
	// Default to "any" if unrecognized
	return true
}

// prepMatches checks if a verb's prep spec matches the command's prep
func prepMatches(verbPrep string, cmdPrep preposition.Spec) bool {
	prep, recognized := preposition.Parse(verbPrep)
	// Preserve the wildcard fallback for legacy unrecognized stored specs.
	return !recognized || prep == preposition.Any || prep == cmdPrep
}

// verbMatches checks if a verb matches a command
func verbMatches(verb dbstore.VerbView, cmd *ParsedCommand, this types.ObjID) bool {
	// Check verb name - try all names in the verb
	nameMatches := false
	for _, name := range verb.Names {
		if verbNameMatches(name, cmd.Verb) {
			nameMatches = true
			break
		}
	}
	if !nameMatches {
		return false
	}

	// Check dobj spec (This in VerbArgs)
	if !argspecMatches(verb.ArgSpec.This, cmd.Dobj, this) {
		return false
	}

	// Check preposition
	if !prepMatches(verb.ArgSpec.Prep, cmd.Prep) {
		return false
	}

	// Check iobj spec (That in VerbArgs)
	if !argspecMatches(verb.ArgSpec.That, cmd.Iobj, this) {
		return false
	}

	return true
}

// HasVerbNameMatch checks dispatch search targets for any matching verb name, ignoring arg specs.
// Search order matches command dispatch: player -> location -> dobj -> iobj.
func HasVerbNameMatch(store *dbstore.Store, player types.ObjID, location types.ObjID, cmd *ParsedCommand) bool {
	if store.HasVerbNameInAncestry(player, cmd.Verb) {
		return true
	}
	if store.HasVerbNameInAncestry(location, cmd.Verb) {
		return true
	}
	if cmd.Dobj != types.ObjNothing && store.HasVerbNameInAncestry(cmd.Dobj, cmd.Verb) {
		return true
	}
	if cmd.Iobj != types.ObjNothing && store.HasVerbNameInAncestry(cmd.Iobj, cmd.Verb) {
		return true
	}
	return false
}

// findDispatchVerb finds the first command verb candidate whose arg specs
// match this parsed command.
func findDispatchVerb(tx *dbstore.StoreTxn, search *dbstore.VerbSearch, objID types.ObjID, cmd *ParsedCommand) (VerbMatch, bool) {
	candidate, found := tx.FindVerbInAncestry(objID, search, func(verb dbstore.VerbView) bool {
		return verbMatches(verb, cmd, objID)
	})
	return VerbMatch{Verb: candidate.Verb, This: objID, VerbLoc: candidate.Definer}, found
}

// FindVerb finds a verb matching the command
// Search order: player -> location -> dobj -> iobj
func FindVerb(store *dbstore.Store, player types.ObjID, location types.ObjID, cmd *ParsedCommand) *VerbMatch {
	if lower := strings.ToLower(cmd.Verb); lower != cmd.Verb {
		normalized := *cmd
		normalized.Verb = lower
		cmd = &normalized
	}
	// The live match only says whether there is a verb to run. The task repeats
	// the search in its own transaction, which decides what runs.
	live := &liveMatch{}
	match, found := findCommandVerb(store.DirectTxn(), &live.search, player, location, cmd)
	if !found {
		return nil
	}
	live.VerbMatch = match
	live.Resolve = func(tx *dbstore.StoreTxn) (VerbMatch, bool) {
		if tx.Repeats(&live.search) {
			return live.VerbMatch, true
		}
		return findCommandVerb(tx, nil, player, location, cmd)
	}
	return &live.VerbMatch
}

// liveMatch is a match with the search that found it, in one allocation.
type liveMatch struct {
	VerbMatch
	search dbstore.VerbSearch
}

func findCommandVerb(tx *dbstore.StoreTxn, search *dbstore.VerbSearch, player, location types.ObjID, cmd *ParsedCommand) (VerbMatch, bool) {
	// 1. Search player
	if match, found := findDispatchVerb(tx, search, player, cmd); found {
		return match, true
	}

	// 2. Search location
	if match, found := findDispatchVerb(tx, search, location, cmd); found {
		return match, true
	}

	// 3. Search direct object
	if cmd.Dobj != types.ObjNothing {
		if match, found := findDispatchVerb(tx, search, cmd.Dobj, cmd); found {
			return match, true
		}
	}

	// 4. Search indirect object
	if cmd.Iobj != types.ObjNothing {
		return findDispatchVerb(tx, search, cmd.Iobj, cmd)
	}

	return VerbMatch{}, false
}

func FindHuhVerb(store *dbstore.Store, player types.ObjID, location types.ObjID, usePlayerHuh bool) *VerbMatch {
	target := location
	if usePlayerHuh {
		target = player
	}
	resolve := func(tx *dbstore.StoreTxn) (VerbMatch, bool) {
		verb, verbLoc, err := tx.FindCallableVerb(target, "huh")
		return VerbMatch{Verb: verb, This: target, VerbLoc: verbLoc}, err == nil
	}
	match, found := resolve(store.DirectTxn())
	if !found {
		return nil
	}
	match.Resolve = resolve
	return &match
}
