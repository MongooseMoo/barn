package types

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unsafe"

	"github.com/MongooseMoo/barn/internal/floattext"
)

// Value is a value-typed tagged union representing every MOO value.
//
// It REPLACES the former Value interface and the boxed concrete types
// (IntValue, FloatValue, ObjValue, ErrValue, BoolValue, UnboundValue, StrValue,
// ListValue, MapValue, WaifValue). There is one and only one Value type.
//
// Encoding:
//   - tag: the discriminator. For externally-visible values it is one of the
//     TYPE_* constants (these are DB-persisted by db/format and MUST NOT be
//     renumbered). Two INTERNAL tags live OUTSIDE that range and are never
//     persisted or externally observable: tagNone (cleared/absent) and
//     tagUnbound (a declared-but-unbound local).
//   - n: the inline scalar payload, an ordinary string's byte length, a
//     compact map's entry count, or an indexed list's length. For scalars,
//     it holds an int64 (bit-reinterpreted via uint64), a float64
//     (math.Float64bits), an object
//     id, an error code, or a bool (0/1). Scalars carry no pointer, so they
//     never allocate and the GC never scans them — this is the whole point of
//     the de-box.
//   - ref: ordinary string bytes, or the payload for append/splice strings,
//     lists, maps and waifs. A string with n == 0 and non-nil ref has a
//     *strRep payload. Empty strings and scalars have nil ref. This is a
//     real pointer so the garbage collector keeps the backing storage alive.
//   - finalization: the construction-time proof for anonymous and WAIF roots.
//     Cold collections still resolve their contents through their own cache.
//
// The struct is three machine words (24 bytes on 64-bit). Constructing a scalar
// Value is zero-alloc.
//
// The None sentinel: the struct has no nil. Its zero value Value{} has tag
// TYPE_INT (== 0), which is a valid integer 0, NOT "none". Absence (the old
// interface-nil: cleared properties, out-of-bounds Get, an empty Result.Val)
// is represented EXPLICITLY by None and tested with IsNone. Do not treat the
// zero value as none.
type Value struct {
	ref          unsafe.Pointer
	n            uint64
	tag          int32
	finalization uint8
	singleByte   bool // An inline string slice known to have one byte per character.
}

// Internal tags, deliberately negative so they never collide with — and are
// never confused for — a persisted TypeCode (all of which are >= 0).
const (
	tagNone    = -1 // replaces interface-nil: CLEAR / OOB Get / empty Result.Val
	tagUnbound = -2 // replaces the old UnboundValue marker
)

// None is the explicit "no value" sentinel. It stands in for every place the
// old representation used a nil Value.
var None = Value{tag: tagNone}

// Unbound is the internal marker for a declared-but-unbound local variable. VM
// variable reads convert it into E_VARNF. It is also Toast's TYPE_NONE value,
// which ^ and $ push for an empty map, so Type() reports TYPE_NONE: operators
// then raise E_TYPE naming "unknown type" as Toast does.
var Unbound = Value{tag: tagUnbound}

// IsNone reports whether v is the None sentinel (absent / cleared value).
func (v Value) IsNone() bool { return v.tag == tagNone }

// IsUnbound reports whether v is the unbound-local marker.
func (v Value) IsUnbound() bool { return v.tag == tagUnbound }

// IsInt reports a MOO integer, excluding the internal sentinels.
func (v Value) IsInt() bool { return v.tag == int32(TYPE_INT) }

// Type returns the MOO type code. The None sentinel is not externally
// observable and reports TYPE_INT; Unbound reports Toast's TYPE_NONE, since ^
// and $ on an empty map push it as an operand (Toast's var_ref(none)).
// Callers distinguish the sentinels with IsNone/IsUnbound.
func (v Value) Type() TypeCode {
	if v.tag < 0 {
		if v.tag == tagUnbound {
			return TYPE_NONE
		}
		return TYPE_INT
	}
	return TypeCode(v.tag)
}

// ---- scalar constructors (zero-alloc) ----------------------------------

// NewInt creates an integer value.
func NewInt(i int64) Value { return Value{tag: int32(TYPE_INT), n: uint64(i)} }

// NewFloat creates a floating-point value, storing the IEEE-754 bits verbatim.
func NewFloat(f float64) Value { return Value{tag: int32(TYPE_FLOAT), n: math.Float64bits(f)} }

// NewObj creates a (regular) object reference.
func NewObj(id ObjID) Value { return Value{tag: int32(TYPE_OBJ), n: uint64(id)} }

// NewAnon creates an anonymous object reference (type code TYPE_ANON).
func NewAnon(id ObjID) Value {
	return Value{tag: int32(TYPE_ANON), n: uint64(id), finalization: valueContainsFinalizers}
}

// NewErr creates an error value.
func NewErr(code ErrorCode) Value { return Value{tag: int32(TYPE_ERR), n: uint64(code)} }

// NewBool creates a boolean value.
func NewBool(b bool) Value {
	var n uint64
	if b {
		n = 1
	}
	return Value{tag: int32(TYPE_BOOL), n: n}
}

// ---- scalar accessors --------------------------------------------------

// Int returns the integer payload (only meaningful when Type()==TYPE_INT).
func (v Value) Int() int64 { return int64(v.n) }

// Float returns the float payload (only meaningful when Type()==TYPE_FLOAT).
func (v Value) Float() float64 { return math.Float64frombits(v.n) }

// Obj returns the object id (meaningful for TYPE_OBJ and TYPE_ANON).
func (v Value) Obj() ObjID { return ObjID(v.n) }

// ID is an alias of Obj kept for migration ergonomics (old ObjValue.ID()).
func (v Value) ID() ObjID { return ObjID(v.n) }

// IsAnonymous reports whether this object reference is anonymous.
func (v Value) IsAnonymous() bool { return v.tag == int32(TYPE_ANON) }

// ErrCode returns the error code (only meaningful when Type()==TYPE_ERR).
func (v Value) ErrCode() ErrorCode { return ErrorCode(v.n) }

// Code is an alias of ErrCode kept for migration ergonomics (old ErrValue.Code()).
func (v Value) Code() ErrorCode { return ErrorCode(v.n) }

// Bool returns the boolean payload (only meaningful when Type()==TYPE_BOOL).
func (v Value) Bool() bool { return v.n != 0 }

// IsNaN reports whether a float value is NaN.
func (v Value) IsNaN() bool { return math.IsNaN(math.Float64frombits(v.n)) }

// IsNaNFloat reports whether v, of any type, is a NaN float. Such a key is
// stored in a map and listed by it, but no lookup finds it, as on Toast.
func (v Value) IsNaNFloat() bool { return v.tag == int32(TYPE_FLOAT) && v.IsNaN() }

// IsInf reports whether a float value is +/-Inf.
func (v Value) IsInf() bool { return math.IsInf(math.Float64frombits(v.n), 0) }

// ---- truthiness --------------------------------------------------------

// Truthy implements MOO truthiness: non-zero numbers, non-empty strings, and
// non-empty lists/maps are truthy; objects, errors, waifs, none and unbound are
// not.
func (v Value) Truthy() bool {
	switch TypeCode(v.tag) {
	case TYPE_INT:
		return int64(v.n) != 0
	case TYPE_FLOAT:
		return math.Float64frombits(v.n) != 0
	case TYPE_BOOL:
		return v.n != 0
	case TYPE_STR:
		return v.ref != nil
	case TYPE_LIST:
		return v.listLength() > 0
	case TYPE_MAP:
		return v.n != 0 || v.goMap().Len() > 0
	default:
		return false
	}
}

// ---- string representation ---------------------------------------------

// String returns the MOO literal representation of the value.
func (v Value) String() string {
	switch TypeCode(v.tag) {
	case TYPE_INT:
		return strconv.FormatInt(int64(v.n), 10)
	case TYPE_FLOAT:
		return formatFloat(math.Float64frombits(v.n))
	case TYPE_OBJ:
		return fmt.Sprintf("#%d", int64(ObjID(v.n)))
	case TYPE_ANON:
		return fmt.Sprintf("*#%d", int64(ObjID(v.n)))
	case TYPE_ERR:
		return ErrorCode(v.n).String()
	case TYPE_BOOL:
		if v.n != 0 {
			return "true"
		}
		return "false"
	case TYPE_STR, TYPE_LIST, TYPE_MAP:
		return v.StringPrefix(math.MaxInt)
	case TYPE_WAIF:
		return v.waifRep().literal()
	case tagUnbound:
		return "<unbound>"
	case tagNone:
		return "None"
	default:
		return "UNKNOWN"
	}
}

// formatFloat renders a float in MOO/ToastStunt style: 15 significant digits
// (printf "%.15g"), with a trailing .0 for integral values and special spellings
// for NaN/Inf.
func formatFloat(f float64) string { return floattext.Format(f) }

// ---- equality ----------------------------------------------------------

// Equal implements MOO deep equality. Booleans equal their integer equivalents
// 0 and 1. Strings compare case-insensitively. NaN never equals anything.
func (v Value) Equal(other Value) bool {
	switch TypeCode(v.tag) {
	case TYPE_INT:
		return (other.tag == int32(TYPE_INT) || other.tag == int32(TYPE_BOOL)) && v.n == other.n
	case TYPE_FLOAT:
		if other.tag != int32(TYPE_FLOAT) {
			return false
		}
		a := math.Float64frombits(v.n)
		b := math.Float64frombits(other.n)
		if math.IsNaN(a) || math.IsNaN(b) {
			return false
		}
		return a == b
	case TYPE_OBJ, TYPE_ANON:
		// F13: dispatch on type FIRST, matching ToastStunt equality()
		// (src/utils.cc:444, cross-type never equal at :484). A regular object and
		// an anonymous object with the same id are NOT equal — the tag carries the
		// anonymous kind. (ffe6704 "Fix F13: ObjValue.Equal must respect anonymous
		// flag"; regression guarded by TestReview_ObjEqualIgnoresAnonFlag.)
		return v.tag == other.tag && v.n == other.n
	case TYPE_ERR:
		return other.tag == int32(TYPE_ERR) && v.n == other.n
	case TYPE_BOOL:
		return (other.tag == int32(TYPE_BOOL) || other.tag == int32(TYPE_INT)) && v.n == other.n
	case TYPE_STR:
		return other.tag == int32(TYPE_STR) && equalStrings(v.Str(), other.Str())
	case TYPE_LIST:
		return other.tag == int32(TYPE_LIST) && v.sliceList().equal(other.sliceList())
	case TYPE_MAP:
		return other.tag == int32(TYPE_MAP) && mapEqual(v, other)
	case TYPE_WAIF:
		return other.tag == int32(TYPE_WAIF) && v.waifRep().equal(other.waifRep())
	case tagNone:
		return other.tag == tagNone
	case tagUnbound:
		return other.tag == tagUnbound
	default:
		return false
	}
}

// SharesStorage reports whether v and other are the same string, list, map or
// WAIF payload: same type, same storage pointer and same inline length. Such
// values hold the same contents. Scalars carry no storage and always report
// false.
func (v Value) SharesStorage(other Value) bool {
	return v.ref != nil && v.ref == other.ref && v.n == other.n && v.tag == other.tag
}

// Identical reports whether v and other are indistinguishable to MOO code: the
// same type and, recursively, the same contents with case-SENSITIVE string
// comparison, bitwise float comparison, and waif identity. Equal is MOO `==`
// (case-insensitive strings, -0.0 == 0.0); Identical is stricter, so a store may
// treat a write of an Identical value as a no-op without changing anything a
// program could observe.
func (v Value) Identical(other Value) bool {
	if v.tag != other.tag {
		return false
	}
	switch TypeCode(v.tag) {
	case TYPE_INT, TYPE_OBJ, TYPE_ANON, TYPE_ERR, TYPE_BOOL, TYPE_FLOAT:
		return v.n == other.n
	case TYPE_STR:
		return v.Str() == other.Str()
	case TYPE_LIST:
		if v.ref == other.ref {
			return true
		}
		if v.n != 0 || other.n != 0 {
			if v.Len() != other.Len() {
				return false
			}
			// Property writes compare the previous value with the result of
			// Set. A difference at either last edit is conclusive. Matching
			// there alone says nothing about independently edited lists.
			for _, candidate := range [...]Value{other, v} {
				if candidate.n != 0 {
					i := candidate.indexedList().edited
					if i != 0 && !v.Get(i).Identical(other.Get(i)) {
						return false
					}
				}
			}
			for i := 1; i <= v.Len(); i++ {
				if !v.Get(i).Identical(other.Get(i)) {
					return false
				}
			}
			return true
		}
		a, b := v.sliceList().elements, other.sliceList().elements
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			// Persistent edits share all unchanged elements. For unboxed
			// scalars the tag and payload decide identity completely.
			if a[i].tag != b[i].tag {
				return false
			}
			if a[i].IsInt() {
				if a[i].n != b[i].n {
					return false
				}
				continue
			}
			if a[i] != b[i] && !a[i].Identical(b[i]) {
				return false
			}
		}
		return true
	case TYPE_MAP:
		return mapIdentical(v, other)
	case TYPE_WAIF:
		return v.waifRep().equal(other.waifRep())
	case tagNone, tagUnbound:
		return true
	default:
		return false
	}
}

func normalizeBinaryString(s string) string {
	// Only a "~" can start an escape; without one the loop below copies s.
	if strings.IndexByte(s, '~') < 0 {
		return s
	}
	var result strings.Builder
	for i := 0; i < len(s); i++ {
		if i+2 < len(s) && s[i] == '~' {
			hi, hiOK := asciiHex(s[i+1])
			lo, loOK := asciiHex(s[i+2])
			if hiOK && loOK && hi<<4|lo < 0x20 {
				result.WriteByte(hi<<4 | lo)
				i += 2
				continue
			}
		}
		result.WriteByte(s[i])
	}
	return result.String()
}

func asciiHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// ---- unified length ----------------------------------------------------

// Len returns the length of a string (bytes), list (elements), or map (entries).
// For any other type it returns 0.
func (v Value) Len() int {
	switch TypeCode(v.tag) {
	case TYPE_STR:
		return v.strByteLen()
	case TYPE_LIST:
		return v.listLength()
	case TYPE_MAP:
		if v.n != 0 {
			return int(v.n)
		}
		return v.goMap().Len()
	default:
		return 0
	}
}

// ---- heap payload helpers ----------------------------------------------
//
// These cast the ref word back to its concrete payload pointer. Typed methods
// such as Get and MapGet call them without checking the tag themselves, so
// each cast checks it. A caller that skipped its Type() check gets a panic
// instead of reading one payload type as another. The check is a bounds check on a
// one-element array: index 0 only for the expected tag, an index-out-of-range
// panic otherwise. A panic call would put these and the typed methods built
// on them over the inlining budget.

var payloadTag [1]struct{}

func (v Value) strRep() *strRep {
	_ = payloadTag[v.tag^int32(TYPE_STR)]
	if v.n != 0 {
		return nil
	}
	return (*strRep)(v.ref)
}

func (v Value) sliceList() *sliceList {
	if v.n != 0 {
		return v.indexedList().contiguous()
	}
	return v.denseList()
}

func (v Value) denseList() *sliceList {
	_ = payloadTag[v.tag^int32(TYPE_LIST)]
	return (*sliceList)(v.ref)
}

func (v Value) listLength() int {
	if v.n != 0 {
		_ = payloadTag[v.tag^int32(TYPE_LIST)]
		return int(v.n)
	}
	return v.denseList().Len()
}

func (v Value) isFlatMap() bool {
	return v.n != 0
}

func (v Value) flatMap() *flatMapHeader {
	_ = payloadTag[uint64(v.tag^int32(TYPE_MAP))|(1-min(v.n, 1))]
	return (*flatMapHeader)(v.ref)
}

func (v Value) goMap() *goMap {
	_ = payloadTag[uint64(v.tag^int32(TYPE_MAP))|v.n]
	return (*goMap)(v.ref)
}

func (v Value) waifRep() *waifRep {
	_ = payloadTag[v.tag^int32(TYPE_WAIF)]
	return (*waifRep)(v.ref)
}
