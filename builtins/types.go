package builtins

import (
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/internal/floattext"
	"github.com/MongooseMoo/barn/types"
)

// builtinTypeof returns the type code of a value
// typeof(value) -> int (TYPE_INT=0, TYPE_OBJ=1, TYPE_STR=2, etc.)
func builtinTypeof(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(typeOfValue(args[0]))
}

func typeOfValue(value types.Value) types.Value { return types.NewInt(int64(value.Type())) }

// builtinTostr converts values to strings and concatenates them
// tostr(value, ...) -> str
// Accepts any number of arguments (0 or more), converts each to string, concatenates
func builtinTostr(ctx *Execution, args []types.Value) types.Result {
	// tostr() with no args returns empty string
	if len(args) == 0 {
		return types.Ok(types.NewStr(""))
	}

	ctx.Session.UpdateContextLimits(ctx.Context)
	if len(args) == 1 {
		// The common single-argument form needs no builder: valueToStr already
		// yields the final string, so skip the copy into and out of a Builder.
		result := valueToStr(args[0])
		if ctx.CheckStringLimit(len(result)) != types.E_NONE {
			return ctx.spaceResult()
		}
		return types.Ok(types.NewStr(result))
	}
	limit := ctx.MaxStringConcat
	if limit <= 0 {
		limit = math.MaxInt
	}
	var result strings.Builder
	// All-string input can reserve its exact size without formatting any
	// values twice. Mixed input keeps the incremental bound below.
	length, allStrings := 0, true
	for _, val := range args {
		if val.Type() != types.TYPE_STR {
			allStrings = false
			break
		}
		size := len(val.Str())
		if size > limit-length {
			return ctx.spaceResult()
		}
		length += size
	}
	if allStrings {
		result.Grow(length)
		for _, val := range args {
			result.WriteString(val.Str())
		}
		return types.Ok(types.NewStr(result.String()))
	}
	// Keep the size already measured for the leading strings and reserve
	// room for a scalar without preallocating for every mixed argument.
	result.Grow(max(length, min(32, limit)))
	var scratch [32]byte
	for _, val := range args {
		var number []byte
		switch val.Type() {
		case types.TYPE_INT:
			number = strconv.AppendInt(scratch[:0], val.Int(), 10)
		case types.TYPE_FLOAT:
			number = floattext.Append(scratch[:0], val.Float())
		case types.TYPE_OBJ:
			number = appendTostrObject(scratch[:0], val.ID())
		default:
			part := valueToStr(val)
			if len(part) > limit-result.Len() {
				return ctx.spaceResult()
			}
			result.WriteString(part)
			continue
		}
		if len(number) > limit-result.Len() {
			return ctx.spaceResult()
		}
		result.Write(number)
	}
	return types.Ok(types.NewStr(result.String()))
}

func appendTostrObject(dst []byte, id types.ObjID) []byte {
	return strconv.AppendInt(append(dst, '#'), int64(id), 10)
}

// valueToStr converts a single value to its string representation
func valueToStr(val types.Value) string {
	switch val.Type() {
	case types.TYPE_STR:
		return val.Str()

	case types.TYPE_INT:
		return strconv.FormatInt(val.Int(), 10)

	case types.TYPE_FLOAT:
		// Delegate to the canonical float formatting (15 significant digits,
		// ToastStunt-compatible) so tostr() matches value output and toliteral().
		return val.String()

	case types.TYPE_OBJ:
		var scratch [21]byte // Object sigil and a signed 64-bit integer.
		return string(appendTostrObject(scratch[:0], val.ID()))

	case types.TYPE_ANON:
		return "*anonymous*"

	case types.TYPE_WAIF:
		return "[[waif]]"

	case types.TYPE_ERR:
		return val.Code().Message()

	case types.TYPE_BOOL:
		if val.Bool() {
			return "true"
		}
		return "false"

	case types.TYPE_LIST:
		return "{list}"

	case types.TYPE_MAP:
		return "[map]"

	default:
		return ""
	}
}

// builtinToint converts a value to an integer
// toint(str) -> int (parse string as integer)
// toint(float) -> int (truncate to integer)
// toint(obj) -> int (object ID)
// toint(int) -> int (identity)
func builtinToint(ctx *Execution, args []types.Value) types.Result {
	if value, ok := tointValue(args[0]); ok {
		return types.Ok(value)
	}
	return types.Err(integerConversionError(args[0]))
}

// integerConversionError is why toint() or toobj() refused val. Toast's
// become_integer (numbers.cc) raises E_FLOAT for a NaN or infinite float.
func integerConversionError(val types.Value) types.ErrorCode {
	if val.Type() == types.TYPE_FLOAT {
		return types.E_FLOAT
	}
	return types.E_TYPE
}

func floatIsReal(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func tointValue(val types.Value) (types.Value, bool) {
	switch val.Type() {
	case types.TYPE_INT:
		// Already an int, return as-is
		return val, true

	case types.TYPE_FLOAT:
		// Truncate float to int
		return types.NewInt(int64(val.Float())), floatIsReal(val.Float())

	case types.TYPE_OBJ:
		// Object ID as int
		return types.NewInt(int64(val.ID())), true

	case types.TYPE_ERR:
		// Error code ordinal as int
		return types.NewInt(int64(val.Code())), true

	case types.TYPE_BOOL:
		if val.Bool() {
			return types.NewInt(1), true
		}
		return types.NewInt(0), true

	case types.TYPE_STR:
		i, _ := toastParseNumber(val.Str(), true)
		return types.NewInt(i), true

	case types.TYPE_NONE:
		// Toast's become_integer (numbers.cc) has no TYPE_NONE case: it logs
		// "Impossible var type" and succeeds, so toint() of the value ^
		// gives on an empty map is an integer (Toast's is uninitialized).
		return types.NewInt(0), true

	default:
		// Cannot convert this type to int
		return types.None, false
	}
}

// builtinTofloat converts a value to a float
// tofloat(int) -> float (convert to float)
// tofloat(str) -> float (parse string as float)
// tofloat(float) -> float (identity)
func builtinTofloat(ctx *Execution, args []types.Value) types.Result {
	value, ok := tofloatValue(args[0])
	if !ok {
		if args[0].Type() == types.TYPE_STR {
			return types.Err(types.E_INVARG)
		}
		return types.Err(types.E_TYPE)
	}
	return types.Ok(value)
}

func tofloatValue(val types.Value) (types.Value, bool) {
	switch val.Type() {
	case types.TYPE_FLOAT:
		// Already a float, return as-is
		return val, true

	case types.TYPE_INT:
		// Convert int to float
		return types.NewFloat(float64(val.Int())), true

	case types.TYPE_OBJ:
		// Object ID as float
		return types.NewFloat(float64(val.ID())), true

	case types.TYPE_ERR:
		// Error code ordinal as float
		return types.NewFloat(float64(val.Code())), true

	case types.TYPE_STR:
		// tofloat requires a complete, finite number.
		f, ok := toastParseFloat(val.Str())
		if !ok || math.IsInf(f, 0) || math.IsNaN(f) {
			return types.None, false
		}
		return types.NewFloat(f), true

	case types.TYPE_NONE:
		// Toast's become_float (numbers.cc) has no TYPE_NONE case: it logs
		// "Impossible var type" and succeeds, so tofloat() of the value ^
		// gives on an empty map is a float (Toast's is uninitialized).
		return types.NewFloat(0), true

	default:
		// Cannot convert this type to float
		return types.None, false
	}
}

// builtinToliteral converts a value to its MOO literal string representation
// toliteral(value) -> str
func builtinToliteral(ctx *Execution, args []types.Value) types.Result {
	ctx.Session.UpdateContextLimits(ctx.Context)
	return taskLiteral(ctx, args[0], ctx.MaxStringConcat)
}

// The literal and its digests see the same private WAIF images, including
// invalidations observed earlier in the task. Formatting does not itself
// reconcile properties or mark an untouched WAIF invalid.
func taskLiteral(ctx *Execution, value types.Value, limit int) types.Result {
	// Render at most one byte past the quota so an exact fit still succeeds.
	maxBytes := math.MaxInt
	if limit > 0 && limit < math.MaxInt {
		maxBytes = limit + 1
	}
	ec := types.E_NONE
	resultStr := value.PublicLiteralWithClasses(maxBytes, func(w types.Value) types.ObjID {
		if ec != types.E_NONE {
			return types.ObjNothing
		}
		var class types.ObjID
		tx := readTxn(ctx)
		if tx == nil {
			return w.Class()
		}
		class, ec = tx.WaifClass(w)
		return class
	})
	if ec != types.E_NONE {
		return types.Err(ec)
	}
	if limit > 0 && len(resultStr) > limit {
		return ctx.spaceResult()
	}

	return types.Ok(types.NewStr(resultStr))
}

// PublicLiteral renders value as toliteral() does, the form Toast's
// unparse_value gives error messages.
func PublicLiteral(value types.Value) string {
	return value.PublicLiteralPrefix(math.MaxInt)
}

// builtinToobj converts a value to an object reference
// toobj(int) -> obj (object with that ID)
// toobj(str) -> obj (parse "#123" format)
// toobj(obj) -> obj (identity)
func builtinToobj(ctx *Execution, args []types.Value) types.Result {
	value, ok := toobjValue(args[0])
	if !ok {
		return types.Err(integerConversionError(args[0]))
	}
	return types.Ok(value)
}

func toobjValue(val types.Value) (types.Value, bool) {
	switch val.Type() {
	case types.TYPE_OBJ:
		return val, true

	case types.TYPE_INT:
		return types.NewObj(types.ObjID(val.Int())), true

	case types.TYPE_FLOAT:
		return types.NewObj(types.ObjID(int64(val.Float()))), floatIsReal(val.Float())

	case types.TYPE_ERR:
		return types.NewObj(types.ObjID(val.Code())), true

	case types.TYPE_BOOL:
		if val.Bool() {
			return types.NewObj(1), true
		}
		return types.NewObj(0), true

	case types.TYPE_STR:
		str := strings.TrimLeft(val.Str(), " ")
		str, _ = strings.CutPrefix(str, "#")
		i, _ := toastParseNumber(str, false)
		return types.NewObj(types.ObjID(i)), true

	case types.TYPE_NONE:
		// bf_toobj (objects.cc) uses become_integer, which succeeds on
		// TYPE_NONE with an uninitialized number; see tointValue.
		return types.NewObj(0), true

	default:
		return types.None, false
	}
}

// builtinEqual tests deep equality of two values
// equal(val1, val2) -> bool
// For maps, this is case-SENSITIVE (unlike == operator)
// Under PROMOTE_NUMBERS a mixed int/float pair compares as doubles at any
// depth (Mongoose ToastStunt bf_equal calls equality(a, b, 1)).
func builtinEqual(ctx *Execution, args []types.Value) types.Result {
	if promotingEqual(ctx, args[0], args[1], strictEqual) {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

// strictEqual performs case-sensitive deep equality comparison
// This is used by equal() builtin, not by == operator
func strictEqual(a, b types.Value) bool {
	// Toast's equality returns at once for the same string storage
	// (utils.cc equality).
	same := a.SharesStorage(b)
	if same && a.Type() == types.TYPE_STR {
		return true
	}

	// For maps, do case-sensitive comparison of keys and values
	if a.Type() == types.TYPE_MAP && b.Type() == types.TYPE_MAP {
		return types.MapEntriesEqual(a, b, func(key, val, otherKey, otherVal types.Value, found bool) (equal, ordered bool) {
			return found && strictEqual(key, otherKey) && strictEqual(val, otherVal), false
		}, orderedPairsStrictEqual)
	}

	// For lists, recursively check with strictEqual. A list that already
	// compared equal to itself needs no second walk; like maps, it does not
	// infer equality from identity, since an element can be NaN.
	if a.Type() == types.TYPE_LIST && b.Type() == types.TYPE_LIST {
		if same && a.StrictSelfEqualProven() {
			return true
		}
		if !strictListElementsEqual(a.Elements(), b.Elements()) {
			return false
		}
		if same {
			a.ProveStrictSelfEqual()
		}
		return true
	}

	// For strings, case-SENSITIVE comparison
	if a.Type() == types.TYPE_STR && b.Type() == types.TYPE_STR {
		return a.Str() == b.Str()
	}

	// For other types, use standard Equal
	return a.Equal(b)
}

func strictListElementsEqual(left, right []types.Value) bool {
	if len(left) != len(right) {
		return false
	}
	for i, item := range left {
		other := right[i]
		if item.Type() == other.Type() {
			switch item.Type() {
			case types.TYPE_INT, types.TYPE_OBJ, types.TYPE_ANON, types.TYPE_ERR, types.TYPE_BOOL:
				if item != other && !item.Equal(other) {
					return false
				}
				continue
			case types.TYPE_FLOAT:
				if item.Float() != other.Float() {
					return false
				}
				continue
			case types.TYPE_STR:
				if item.Str() != other.Str() {
					return false
				}
				continue
			}
		}
		if !strictEqual(item, other) {
			return false
		}
	}
	return true
}

func orderedPairsStrictEqual(aPairs, bPairs [][2]types.Value) bool {
	for i, ap := range aPairs {
		bp := bPairs[i]
		if !strictEqual(ap[0], bp[0]) || !strictEqual(ap[1], bp[1]) {
			return false
		}
	}
	return true
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// listToString converts a list value to its MOO string representation
// mapToString converts a map value to its MOO string representation

func typesDescriptors() []Descriptor {
	return []Descriptor{
		function("typeof", Pure, builtinTypeof, 1, 1, -1).frameless(),
		function("tostr", Ambient, builtinTostr, 0, -1).repeatable(),
		function("toint", Pure, builtinToint, 1, 1, -1),
		function("tofloat", Pure, builtinTofloat, 1, 1, -1),
		function("toliteral", Ambient, builtinToliteral, 1, 1, -1).repeatable(),
		function("toobj", Pure, builtinToobj, 1, 1, -1),
		function("equal", Pure, builtinEqual, 2, 2, -1, -1),
	}
}
