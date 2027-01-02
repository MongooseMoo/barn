package builtins

import (
	"cmp"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// LAYER 7.2: LIST BUILTINS
// ============================================================================

// builtinListappend inserts value after the specified position
// listappend(list, value [, index]) -> list
// Index range: 0 to length(list), default: length(list) (appends)
func builtinListappend(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	value := args[1]

	// Default: append to end
	index := list.Len()
	if len(args) == 3 {
		if args[2].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		// Toast list.cc insert_or_append adds one to the 64-bit index and
		// keeps the low 32 bits.
		index = min(max(int(int32(args[2].Int()+1)), 1), list.Len()+1) - 1
	}

	// Insert after index
	result := list.InsertAt(index+1, value)

	// Check size limit
	if ctx.Session.CheckEditLimitForTask(ctx.Context, list, result, types.None, value) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinListinsert inserts value before the specified position
// listinsert(list, value [, index]) -> list
// Index range: 1 to length(list)+1, default: 1 (prepend)
// Out of bounds indices are clamped
func builtinListinsert(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	value := args[1]

	// Default: insert at beginning
	index := 1
	if len(args) == 3 {
		if args[2].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		// Toast list.cc insert_or_append keeps the low 32 bits of the index,
		// then clamps it to the valid range.
		index = min(max(int(int32(args[2].Int())), 1), list.Len()+1)
	}

	// Insert at index (1-based)
	result := list.InsertAt(index, value)

	// Check size limit
	if ctx.Session.CheckEditLimitForTask(ctx.Context, list, result, types.None, value) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinListdelete removes element at index
// listdelete(list, index) -> list
func builtinListdelete(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	if args[1].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}

	index := int(args[1].Int())
	if index < 1 || index > list.Len() {
		return types.Err(types.E_RANGE)
	}

	result := list.DeleteAt(index)

	// Check size limit (even for deletions, to be thorough)
	if ctx.Session.CheckListLimitForTask(ctx.Context, result) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinListset replaces element at index
// listset(list, value, index) -> list
func builtinListset(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	value := args[1]

	if args[2].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}

	// Toast list.cc bf_listset keeps the low 32 bits of the index.
	index := int(int32(args[2].Int()))
	if index < 1 || index > list.Len() {
		return types.Err(types.E_RANGE)
	}

	result := list.Set(index, value)

	// Check size limit
	if ctx.Session.CheckEditLimitForTask(ctx.Context, list, result, types.NewInt(int64(index)), value) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinSetadd adds value if not already present
// setadd(list, value) -> list
func builtinSetadd(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	value := args[1]

	// Check if value already exists
	if setIndex(ctx, list, value) != 0 {
		// Toast list.cc bf_setadd checks the returned list whether or not
		// the value was added.
		if ctx.Session.CheckListLimitForTask(ctx.Context, list) != types.E_NONE {
			return ctx.spaceResult()
		}
		return types.Ok(list)
	}

	// Not present, append
	result := list.Append(value)

	// Check size limit
	if ctx.Session.CheckEditLimitForTask(ctx.Context, list, result, types.None, value) != types.E_NONE {
		return ctx.spaceResult()
	}

	return types.Ok(result)
}

// builtinSetremove removes first occurrence of value
// setremove(list, value) -> list
func builtinSetremove(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	value := args[1]

	// Remove the first occurrence; an absent value leaves the list unchanged.
	result := list
	if i := setIndex(ctx, list, value); i != 0 {
		result = list.DeleteAt(i)
	}

	// Toast list.cc bf_setremove checks the returned list whether or not the
	// value was found.
	if ctx.Session.CheckListLimitForTask(ctx.Context, result) != types.E_NONE {
		return ctx.spaceResult()
	}
	return types.Ok(result)
}

// promotingEqual is base, or under PROMOTE_NUMBERS base with a mixed int/float
// pair compared as doubles at any depth (Mongoose ToastStunt utils.cc
// equality()).
func promotingEqual(ctx *Execution, a, b types.Value, base func(a, b types.Value) bool) bool {
	if ctx != nil && ctx.RuntimeOptions.PromoteNumbers {
		return types.PromotedEqual(a, b, base)
	}
	return base(a, b)
}

// setIndex is Toast's ismember(value, list, 0) for setadd and setremove.
func setIndex(ctx *Execution, list, value types.Value) int {
	if ctx == nil || !ctx.RuntimeOptions.PromoteNumbers {
		return list.SetIndex(value)
	}
	for i, item := range list.Elements() {
		if types.PromotedEqual(value, item, types.Value.Equal) {
			return i + 1
		}
	}
	return 0
}

// builtinIsMember tests if value is in list
// is_member(value, list) -> int (1-based index or 0)
func builtinIsMember(ctx *Execution, args []types.Value) types.Result {
	caseMatters := true
	if len(args) == 3 {
		var ok bool
		if caseMatters, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}

	value := args[0]

	switch args[1].Type() {
	case types.TYPE_LIST:
		if value.Type() == types.TYPE_STR {
			return types.Ok(types.NewInt(int64(args[1].ListIndexOfString(value.Str(), caseMatters))))
		}
		if index, handled := args[1].ListIndexOfScalar(value, ctx != nil && ctx.RuntimeOptions.PromoteNumbers); handled {
			return types.Ok(types.NewInt(int64(index)))
		}
		// Find value in list (case-sensitive for strings)
		for i, item := range args[1].Elements() {
			if memberEqual(ctx, item, value, caseMatters) {
				return types.Ok(types.NewInt(int64(i + 1)))
			}
		}
		return types.Ok(types.NewInt(0))

	case types.TYPE_MAP:
		// Map membership returns the first matching value's 1-based position
		// in the map's tree order.
		var position, match int64
		args[1].VisitMapPairs(func(_ types.Value, item types.Value) bool {
			position++
			equal := memberEqual(ctx, item, value, caseMatters)
			if equal {
				match = position
			}
			return !equal
		})
		return types.Ok(types.NewInt(match))

	default:
		return types.Err(types.E_INVARG)
	}
}

func memberEqual(ctx *Execution, a, b types.Value, caseMatters bool) bool {
	if caseMatters {
		return promotingEqual(ctx, a, b, strictEqual)
	}
	return promotingEqual(ctx, a, b, types.Value.Equal)
}

// builtinSort sorts a list, matching ToastStunt's bf_sort / sort_callback.
//
// Signature (toaststunt src/list.cc:1779, sort_callback 947-1020):
//
//		sort(list [, keys] [, natural] [, reverse]) -> list
//		register_function("sort", 1, 4, ..., TYPE_LIST, TYPE_LIST, TYPE_FLAG, TYPE_FLAG)
//
//	  - keys (LIST):    parallel list to sort BY; an empty list means "sort by the
//	    list itself". When non-empty it must have the same length as list, else
//	    E_INVARG, and the returned elements come from list (not keys).
//	  - natural (FLAG): when true, strings compare with natural order (strnatcasecmp).
//	  - reverse (FLAG): when true, the sorted order is reversed.
//
// Errors: bad arity -> E_ARGS; wrong arg types -> E_TYPE (Toast enforces these via
// register_function's type tokens); the sort-key list must be homogeneous and made
// of scalar sortable values (INT/FLOAT/OBJ/ERR/STR) or E_TYPE; an empty list/empty
// keys yields {}. String comparison is case-insensitive (strcasecmp), matching Toast.
//
// sort() is a threaded builtin (see threaded.go). The argument checks above are
// register_function's and always raise; the length and element errors come from
// sort_callback, so they are raised only when the call is threaded and are
// otherwise returned as the call's value.
func builtinSort(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	// arg 2: keys. Empty keys list == identity (sort by the list itself).
	var keys types.Value
	useKeys := false
	if len(args) >= 2 {
		if args[1].Type() != types.TYPE_LIST {
			return types.Err(types.E_TYPE)
		}
		keys = args[1]
		useKeys = keys.Len() > 0
	}

	// arg 3: natural flag. arg 4: reverse flag. Both is_true.
	var natural, reverse, ok bool
	if len(args) >= 3 {
		if natural, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}
	if len(args) >= 4 {
		if reverse, ok = flagArg(args[3]); !ok {
			return types.Err(types.E_TYPE)
		}
	}
	return backgroundValue(ctx, func() types.Value {
		return sortCallback(list, keys, useKeys, natural, reverse)
	}, list, keys)
}

// sortCallback is Toast's sort_callback: it returns the sorted list, or an
// error value for mismatched keys or unsortable elements.
func sortCallback(list, keys types.Value, useKeys, natural, reverse bool) types.Value {
	// The list we actually compare on: the keys list if provided, else list.
	sortList := list
	if useKeys {
		sortList = keys
	}

	n := sortList.Len()
	if n == 0 {
		return types.NewEmptyList()
	}
	if useKeys && list.Len() != keys.Len() {
		return types.NewErr(types.E_INVARG)
	}

	// All sort-key elements must share the first element's type and be a scalar
	// sortable value. LIST/MAP/ANON/WAIF (and any type mismatch) -> E_TYPE.
	keysElements := sortList.Elements()
	keyType := keysElements[0].Type()
	for _, key := range keysElements {
		t := key.Type()
		if t != keyType || t == types.TYPE_LIST || t == types.TYPE_MAP ||
			t == types.TYPE_ANON || t == types.TYPE_WAIF {
			return types.NewErr(types.E_TYPE)
		}
	}

	switch keyType {
	case types.TYPE_INT, types.TYPE_FLOAT, types.TYPE_OBJ, types.TYPE_ERR, types.TYPE_STR:
	default:
		// Toast's VarCompare logs this at every comparison and leaves the
		// values as they are; once for each call says the same.
		if n > 1 {
			slog.Warn("Unknown type in sort compare: " + strconv.Itoa(int(keyType)))
		}
	}

	// Keep the small-list insertion sort and its compact index buffer.
	if n > 12 {
		switch {
		case keyType == types.TYPE_INT && !useKeys:
			return sortIntegers(list, reverse)
		case keyType == types.TYPE_INT:
			return sortByKeys(list, keysElements, reverse, types.Value.Int, cmp.Compare[int64])
		case keyType == types.TYPE_STR && !natural:
			return sortByKeys(list, keysElements, reverse, types.Value.Str, strcasecmp)
		}
	}

	// Sort indices so a keys-driven sort can map back into list.
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(i, j int) int {
		a, b := keysElements[i], keysElements[j]
		if keyType == types.TYPE_STR {
			if natural {
				return strnatcasecmp(a.Str(), b.Str())
			}
			return strcasecmp(a.Str(), b.Str())
		}
		if sortLess(a, b, natural) {
			return -1
		}
		if sortLess(b, a, natural) {
			return 1
		}
		return 0
	})
	if reverse {
		for i, j := 0, len(idx)-1; i < j; i, j = i+1, j-1 {
			idx[i], idx[j] = idx[j], idx[i]
		}
	}

	result := make([]types.Value, n)
	elements := list.Elements()
	for p, it := range idx {
		result[p] = elements[it]
	}
	return list.WithPermutedElements(result)
}

func sortIntegers(list types.Value, reverse bool) types.Value {
	elements := list.Elements()
	keys := make([]int64, len(elements))
	for i, value := range elements {
		keys[i] = value.Int()
	}
	slices.Sort(keys)
	if reverse {
		slices.Reverse(keys)
	}
	result := make([]types.Value, len(keys))
	for i, key := range keys {
		result[i] = types.NewInt(key)
	}
	return list.WithPermutedElements(result)
}

func sortByKeys[K any](list types.Value, keys []types.Value, reverse bool, key func(types.Value) K, compare func(K, K) int) types.Value {
	type item struct {
		key   K
		index int
	}
	items := make([]item, len(keys))
	for i, value := range keys {
		items[i] = item{key: key(value), index: i}
	}
	slices.SortFunc(items, func(a, b item) int {
		if order := compare(a.key, b.key); order != 0 {
			return order
		}
		// Use the original position to retain the stable ascending order.
		return cmp.Compare(a.index, b.index)
	})
	if reverse {
		slices.Reverse(items)
	}
	result := make([]types.Value, len(items))
	elements := list.Elements()
	for i, item := range items {
		result[i] = elements[item.index]
	}
	return list.WithPermutedElements(result)
}

// sortLess implements Toast's VarCompare (list.cc:980-1006): numeric ordering for
// INT/FLOAT/OBJ, error-code ordering for ERR, and case-insensitive (optionally
// natural) ordering for STR. Both operands are guaranteed the same scalar type.
func sortLess(a, b types.Value, natural bool) bool {
	switch a.Type() {
	case types.TYPE_INT:
		return a.Int() < b.Int()
	case types.TYPE_FLOAT:
		return a.Float() < b.Float()
	case types.TYPE_OBJ, types.TYPE_ANON:
		return a.ID() < b.ID()
	case types.TYPE_ERR:
		return a.Code() < b.Code()
	case types.TYPE_STR:
		bs := b.Str()
		if natural {
			return strnatcasecmp(a.Str(), bs) < 0
		}
		return strcasecmp(a.Str(), bs) < 0
	default:
		// Toast's VarCompare returns 0 for other types; treat as equal.
		return false
	}
}

// builtinReverse reverses a list or string
// reverse(list) -> list
// reverse(str) -> str
func builtinReverse(ctx *Execution, args []types.Value) types.Result {
	if v, ok := reverseValue(args[0]); ok {
		return types.Ok(v)
	}
	return types.Err(types.E_INVARG)
}

func reverseValue(value types.Value) (types.Value, bool) {
	switch value.Type() {
	case types.TYPE_LIST:
		return value.Reverse(), true
	case types.TYPE_STR:
		s := value.Str()
		if len(s) <= 1 {
			return value, true
		}
		out := make([]byte, len(s))
		// Avoid a separate character count on short strings.
		if len(s) > 128 && value.StrIsSingleByte() {
			for i := range out {
				out[i] = s[len(s)-1-i]
			}
		} else {
			for end := len(s); end > 0; {
				dst := len(s) - end
				if last := s[end-1]; last < utf8.RuneSelf {
					out[dst] = last
					end--
					continue
				}
				start := charStartBefore(s, end)
				copy(out[dst:], s[start:end])
				end = start
			}
		}
		// The result owns out exclusively. No writable alias survives this call.
		return types.NewStr(unsafe.String(unsafe.SliceData(out), len(out))), true
	default:
		return types.None, false
	}
}

// builtinUnique removes duplicate elements
// unique(list) -> list
func builtinUnique(ctx *Execution, args []types.Value) types.Result {
	list := args[0]

	// Bucket by properties that are identical whenever Value.Equal is true, then
	// use Equal inside each bucket. This preserves setadd's equality semantics
	// without comparing every distinct scalar against every earlier value.
	unique := make([]types.Value, 0, list.Len())
	scratch, pool := borrowUniqueScratch(list.Len())
	if pool != nil {
		defer func() {
			clear(scratch.heads)
			pool.Put(scratch)
		}()
	}
	bucketHeads := scratch.heads
	previousInBucket := scratch.previous[:0]
	for i, elem := range list.Elements() {
		key := uniqueKey(elem, i)
		dup := false
		for cursor := bucketHeads[key]; cursor != 0; cursor = previousInBucket[cursor-1] {
			if unique[cursor-1].Equal(elem) {
				dup = true
				break
			}
		}
		if !dup {
			unique = append(unique, elem)
			previousInBucket = append(previousInBucket, bucketHeads[key])
			bucketHeads[key] = len(unique)
		}
	}

	return types.Ok(types.NewList(unique))
}

type uniqueBucketKey struct {
	typeCode  types.TypeCode
	kind      uint8
	scalar    uint64
	text      string
	reference types.WaifIdentity
	length    int
}

type uniqueScratch struct {
	heads    map[uniqueBucketKey]int
	previous []int
}

// Separate size classes keep large requests from lending oversized maps to
// small calls. Requests above the largest class are never retained.
var uniqueScratchPools [12]sync.Pool

func borrowUniqueScratch(n int) (*uniqueScratch, *sync.Pool) {
	size, class := 8, 0
	for size < n && class < len(uniqueScratchPools)-1 {
		size *= 2
		class++
	}
	var pool *sync.Pool
	if n <= size {
		pool = &uniqueScratchPools[class]
		if scratch, ok := pool.Get().(*uniqueScratch); ok {
			return scratch, pool
		}
	} else {
		size = n
	}
	return &uniqueScratch{heads: make(map[uniqueBucketKey]int, size), previous: make([]int, 0, size)}, pool
}

const (
	uniqueScalar uint8 = iota
	uniqueString
	uniqueReference
	uniqueCollection
	uniqueNone
	uniqueUnbound
	uniqueAlwaysDistinct
)

func uniqueKey(value types.Value, position int) uniqueBucketKey {
	if value.IsNone() {
		return uniqueBucketKey{kind: uniqueNone}
	}
	if value.IsUnbound() {
		return uniqueBucketKey{kind: uniqueUnbound}
	}

	key := uniqueBucketKey{typeCode: value.Type()}
	switch value.Type() {
	case types.TYPE_INT:
		key.kind = uniqueScalar
		key.scalar = uint64(value.Int())
	case types.TYPE_FLOAT:
		f := value.Float()
		if math.IsNaN(f) {
			key.kind = uniqueAlwaysDistinct
			key.scalar = uint64(position)
			return key
		}
		if f == 0 {
			f = 0 // Equal treats positive and negative zero as the same value.
		}
		key.kind = uniqueScalar
		key.scalar = math.Float64bits(f)
	case types.TYPE_OBJ, types.TYPE_ANON:
		key.kind = uniqueScalar
		key.scalar = uint64(value.Obj())
	case types.TYPE_ERR:
		key.kind = uniqueScalar
		key.scalar = uint64(value.ErrCode())
	case types.TYPE_BOOL:
		key.kind = uniqueScalar
		key.typeCode = types.TYPE_INT
		if value.Bool() {
			key.scalar = 1
		}
	case types.TYPE_STR:
		key.kind = uniqueString
		key.text = types.StringEqualityKey(value.Str())
	case types.TYPE_WAIF:
		key.kind = uniqueReference
		key.reference = value.WaifIdentity()
	case types.TYPE_LIST, types.TYPE_MAP:
		key.kind = uniqueCollection
		key.length = value.Len()
	default:
		key.kind = uniqueAlwaysDistinct
		key.scalar = uint64(position)
	}
	return key
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// strcasecmp is a byte-wise, ASCII case-insensitive string compare matching the
// libc strcasecmp() that Toast's VarCompare uses for default string sorting.
func strcasecmp(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		ca, cb := asciiLower(a[i]), asciiLower(b[i])
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

// strnatcasecmp is a faithful port of strnatcasecmp() from Toast's
// dependencies/strnatcmp.c (strnatcmp0 with fold_case=1): natural-order, ASCII
// case-insensitive comparison used when sort()'s natural flag is set on strings.
func strnatcasecmp(a, b string) int {
	ai, bi := 0, 0
	for {
		ca, cb := byteAt(a, ai), byteAt(b, bi)

		// skip over leading spaces
		for isSpaceByte(ca) {
			ai++
			ca = byteAt(a, ai)
		}
		for isSpaceByte(cb) {
			bi++
			cb = byteAt(b, bi)
		}

		// process a run of digits
		if isDigitByte(ca) && isDigitByte(cb) {
			var result, equalRunLen int
			if ca == '0' || cb == '0' {
				result, equalRunLen = natCompareLeft(a, ai, b, bi)
			} else {
				result, equalRunLen = natCompareRight(a, ai, b, bi)
			}
			if result != 0 {
				return result
			}
			ai += equalRunLen
			bi += equalRunLen
			continue
		}

		if ca == 0 && cb == 0 {
			return 0
		}

		ca, cb = asciiUpper(ca), asciiUpper(cb)
		if ca < cb {
			return -1
		}
		if ca > cb {
			return 1
		}
		ai++
		bi++
	}
}

// natCompareRight mirrors compare_right() in strnatcmp.c: the longest run of
// digits wins, ties broken by the greatest value (remembered in bias). For
// identical runs it returns the length already compared.
func natCompareRight(a string, ai int, b string, bi int) (int, int) {
	start := ai
	bias := 0
	for {
		ca, cb := byteAt(a, ai), byteAt(b, bi)
		switch {
		case !isDigitByte(ca) && !isDigitByte(cb):
			return bias, ai - start
		case !isDigitByte(ca):
			return -1, 0
		case !isDigitByte(cb):
			return 1, 0
		case ca < cb:
			if bias == 0 {
				bias = -1
			}
		case ca > cb:
			if bias == 0 {
				bias = 1
			}
		}
		ai++
		bi++
	}
}

// natCompareLeft mirrors compare_left() in strnatcmp.c: the first differing
// digit wins (used for fractional / zero-leading runs). For identical runs it
// returns the length already compared.
func natCompareLeft(a string, ai int, b string, bi int) (int, int) {
	start := ai
	for {
		ca, cb := byteAt(a, ai), byteAt(b, bi)
		switch {
		case !isDigitByte(ca) && !isDigitByte(cb):
			return 0, ai - start
		case !isDigitByte(ca):
			return -1, 0
		case !isDigitByte(cb):
			return 1, 0
		case ca < cb:
			return -1, 0
		case ca > cb:
			return 1, 0
		}
		ai++
		bi++
	}
}

// byteAt returns s[i], or 0 when out of range, emulating C NUL termination.
func byteAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func asciiUpper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - ('a' - 'A')
	}
	return c
}

func isDigitByte(c byte) bool { return c >= '0' && c <= '9' }

func isSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	default:
		return false
	}
}

// builtinSlice: slice(list [, index] [, default_value]) → LIST
// Extracts elements from each item in a list of lists, strings, or maps.
func builtinSlice(ctx *Execution, args []types.Value) types.Result {
	// First arg must be a list
	if args[0].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	list := args[0]

	// Default index is 1
	index := types.NewInt(1)
	if len(args) >= 2 {
		index = args[1]
	}

	// Optional default value (only for map key lookups)
	var defaultValue types.Value
	hasDefault := len(args) >= 3
	if hasDefault {
		defaultValue = args[2]
	}

	result := make([]types.Value, 0, list.Len())

	switch index.Type() {
	case types.TYPE_INT:
		// Single integer index
		i := int(index.Int())
		if i < 1 {
			return types.Err(types.E_RANGE)
		}

		for j := 1; j <= list.Len(); j++ {
			elem := list.Get(j)
			switch elem.Type() {
			case types.TYPE_LIST:
				if i > elem.Len() {
					return types.Err(types.E_RANGE)
				}
				result = append(result, elem.Get(i))
			case types.TYPE_STR:
				length := elem.StrCharLen()
				if i > length {
					return types.Err(types.E_RANGE)
				}
				s := elem.Str()
				if length == len(s) {
					result = append(result, types.NewStr(s[i-1:i]))
				} else {
					result = append(result, types.NewStr(types.CharSlice(s, i-1, i)))
				}
			default:
				return types.Err(types.E_INVARG)
			}
		}

	case types.TYPE_LIST:
		// List of indices
		if index.Len() == 0 {
			return types.Err(types.E_RANGE)
		}

		// Validate all indices are positive integers
		indices := make([]int, index.Len())
		for k := 1; k <= index.Len(); k++ {
			idxVal := index.Get(k)
			if idxVal.Type() != types.TYPE_INT {
				return types.Err(types.E_INVARG)
			}
			if idxVal.Int() < 1 {
				return types.Err(types.E_RANGE)
			}
			indices[k-1] = int(idxVal.Int())
		}

		for j := 1; j <= list.Len(); j++ {
			elem := list.Get(j)
			subResult := make([]types.Value, 0, len(indices))

			switch elem.Type() {
			case types.TYPE_LIST:
				for _, i := range indices {
					if i > elem.Len() {
						return types.Err(types.E_RANGE)
					}
					subResult = append(subResult, elem.Get(i))
				}
			case types.TYPE_STR:
				cv := types.NewCharView(elem)
				for _, i := range indices {
					if i > cv.Len() {
						return types.Err(types.E_RANGE)
					}
					subResult = append(subResult, types.NewStr(cv.At(i-1)))
				}
			default:
				return types.Err(types.E_INVARG)
			}

			result = append(result, types.NewList(subResult))
		}

	case types.TYPE_STR:
		// String key for map lookups
		for _, elem := range list.Elements() {
			if elem.Type() != types.TYPE_MAP {
				return types.Err(types.E_INVARG)
			}

			val, found := elem.MapGet(index)
			if found {
				result = append(result, val)
			} else if hasDefault {
				result = append(result, defaultValue)
			}
			// If not found and no default, skip (don't append anything)
		}

	default:
		return types.Err(types.E_INVARG)
	}

	return types.Ok(types.NewList(result))
}

// builtinValidateStringLines implements the Mongoose fork's
// validate_string_lines(LIST): 1 when every row is a string without LF or CR.
// Rows are checked in order, so the first offending row decides: E_TYPE for a
// non-string, E_INVARG for a line break.
func builtinValidateStringLines(ctx *Execution, args []types.Value) types.Result {
	for _, row := range args[0].Elements() {
		if row.Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		if strings.ContainsAny(row.Str(), "\n\r") {
			return types.Err(types.E_INVARG)
		}
	}
	return types.Ok(types.NewInt(1))
}

func listsDescriptors() []Descriptor {
	return []Descriptor{
		function("listappend", Ambient, builtinListappend, 2, 3, 4, -1, 0).memoized(),
		function("listinsert", Ambient, builtinListinsert, 2, 3, 4, -1, 0).memoized(),
		function("listdelete", Ambient, builtinListdelete, 2, 2, 4, 0).memoized(),
		function("listset", Ambient, builtinListset, 3, 3, 4, -1, 0).memoized(),
		function("setadd", Ambient, builtinSetadd, 2, 2, 4, -1).memoized(),
		function("setremove", Ambient, builtinSetremove, 2, 2, 4, -1).memoized(),
		function("is_member", Ambient, builtinIsMember, 2, 3, -1, -1, argFlag).memoized(),
		function("sort", Ambient, builtinSort, 1, 4, 4, 4, argFlag, argFlag),
		function("reverse", Pure, builtinReverse, 1, 1, -1).memoized(),
		function("unique", Pure, builtinUnique, 1, 1, 4).plainArityError().hidden().withCapability(config.BarnExtensions),
		function("slice", Pure, builtinSlice, 1, 3, 4, -1, -1),
		function("validate_string_lines", Pure, builtinValidateStringLines, 1, 1, 4).withCapability(config.BarnExtensions),
	}
}
