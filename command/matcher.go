package command

import (
	"strconv"
	"strings"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// MatchObject resolves an object name string to an object ID
// Searches: special syntax (#N, me, here) -> inventory -> room contents
func MatchObject(store *dbstore.Store, player types.ObjID, location types.ObjID, name string) types.ObjID {
	m := objectMatcher{tx: store.DirectTxn(), player: player, location: location}
	return m.match(name)
}

type objectMatcher struct {
	tx               *dbstore.StoreTxn
	player, location types.ObjID
	inventory, room  []types.ObjID
	loaded           bool
}

func (m *objectMatcher) match(name string) types.ObjID {
	if name == "" {
		return types.ObjNothing
	}

	// Handle #<number> syntax
	if strings.HasPrefix(name, "#") {
		var num int64
		// Toast's strtol accepts a bare # as object zero.
		if len(name) > 1 {
			var err error
			num, err = strconv.ParseInt(name[1:], 10, 64)
			if err != nil {
				return types.ObjFailedMatch
			}
		}
		if num < 0 {
			return types.ObjFailedMatch
		}
		// Check if object exists
		if m.tx.Valid(types.ObjID(num)) {
			return types.ObjID(num)
		}
		return types.ObjFailedMatch
	}

	// Handle special words (case-insensitive)
	nameLower := strings.ToLower(name)
	if nameLower == "me" {
		return m.player
	}
	if nameLower == "here" {
		return m.location
	}

	if !m.loaded {
		inventory, ec := m.tx.Contents(m.player)
		if ec != types.E_NONE {
			return types.ObjFailedMatch
		}
		m.inventory = inventory
		m.room, _ = m.tx.Contents(m.location)
		m.loaded = true
	}
	return findMatch(m.tx, m.inventory, m.room, nameLower)
}

// findMatch scans inventory then room. A unique exact match takes precedence
// over any prefix matches, so only a second distinct exact match can end the scan.
func findMatch(tx *dbstore.StoreTxn, inventory []types.ObjID, room []types.ObjID, searchLower string) types.ObjID {
	var exact, prefix types.ObjID
	var foundExact, foundPrefix, ambiguousPrefix bool
	for _, objs := range [2][]types.ObjID{inventory, room} {
		for _, objID := range objs {
			name, errCode := tx.ObjectName(objID)
			if errCode != types.E_NONE {
				continue
			}
			isExact := lowerEquals(name, searchLower)
			isPrefix := lowerHasPrefix(name, searchLower)
			if !isExact || !isPrefix {
				tx.VisitAliasStrings(objID, func(alias string) bool {
					isExact = isExact || lowerEquals(alias, searchLower)
					isPrefix = isPrefix || lowerHasPrefix(alias, searchLower)
					return !isExact || !isPrefix
				})
			}
			if isExact {
				if foundExact && exact != objID {
					return types.ObjAmbiguous
				}
				exact, foundExact = objID, true
			}
			if isPrefix {
				if !foundPrefix {
					prefix, foundPrefix = objID, true
				} else if prefix != objID {
					ambiguousPrefix = true
				}
			}
		}
	}
	if foundExact {
		return exact
	}
	if ambiguousPrefix {
		return types.ObjAmbiguous
	}
	if foundPrefix {
		return prefix
	}
	return types.ObjFailedMatch
}

// lowerEquals reports strings.ToLower(s) == lower without allocating for ASCII s.
func lowerEquals(s, lower string) bool {
	if !isASCII(s) {
		return strings.ToLower(s) == lower
	}
	return len(s) == len(lower) && asciiLowerPrefix(s, lower)
}

// lowerHasPrefix reports strings.HasPrefix(strings.ToLower(s), lower) without
// allocating for ASCII s.
func lowerHasPrefix(s, lower string) bool {
	if !isASCII(s) {
		return strings.HasPrefix(strings.ToLower(s), lower)
	}
	return len(s) >= len(lower) && asciiLowerPrefix(s, lower)
}

// asciiLowerPrefix compares lower against the ASCII-lowered first len(lower)
// bytes of s. The caller guarantees s is ASCII and len(s) >= len(lower).
func asciiLowerPrefix(s, lower string) bool {
	for i := 0; i < len(lower); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
