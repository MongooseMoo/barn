// Package slotop describes non-escaping uses of a property. These are
// validation hints only: ordinary MOO instructions still compute every result.
package slotop

import "github.com/MongooseMoo/barn/types"

type Kind uint8

const (
	Invalid Kind = iota
	Add
	Subtract
	Append
	SetAdd
	SetRemove
	Trim // keep the last Arg elements of a list
	Delete
	NestedSet
	AliasSet
	NestedRead
	Presence
	AliasRead
	Member
	Compare
	Length
	Truth   // whether x.p is true
	Type    // typeof(x.p)
	Discard // the statement x.p; only shows that x.p can be read
	Lookup  // the receiver of x.p:get(Arg, default)
)

func (k Kind) Writes() bool { return k >= Add && k <= AliasSet }

type Comparison uint8

const (
	EQ Comparison = iota
	NE
	LT
	LE
	GT
	GE
)

func (cmp Comparison) Test(x, y int64) bool {
	switch cmp {
	case EQ:
		return x == y
	case NE:
		return x != y
	case LT:
		return x < y
	case LE:
		return x <= y
	case GT:
		return x > y
	default:
		return x >= y
	}
}

// A nonzero Slot denotes an already bound local (one-based).
type Operand struct {
	Slot  int
	Value types.Value
}
type Plan struct {
	Escapes     bool
	Guarded     bool
	Kind        Kind
	Compare     Comparison
	Arg, Second Operand
	OtherKeys   []Operand // further exact subscripts of a private map alias
	Builtin     int       // one-based, for protected-builtin redirects
	Typeof      int       // the same, for the typeof in the verb a Lookup calls
	Call        int       // the call site of a Lookup, as an offset in the code
}
