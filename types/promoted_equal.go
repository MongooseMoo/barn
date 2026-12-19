package types

// PromotedEqual is MOO equality under PROMOTE_NUMBERS. The Mongoose ToastStunt
// fork's equality() (src/utils.cc) compares a mixed integer and float pair as
// doubles, and listequal() (src/list.cc) and mapequal() (src/map.cc) call
// equality() for every element, key and value, so the coercion holds at any
// depth. mapequal() walks both maps in key order and pairs entries by position.
// base is the same equality without promotion: Value.Equal for ==, the
// case-sensitive comparison for equal().
func PromotedEqual(a, b Value, base func(a, b Value) bool) bool {
	if base(a, b) {
		return true
	}
	switch TypeCode(a.tag) {
	case TYPE_INT:
		return TypeCode(b.tag) == TYPE_FLOAT && float64(a.Int()) == b.Float()
	case TYPE_FLOAT:
		return TypeCode(b.tag) == TYPE_INT && a.Float() == float64(b.Int())
	case TYPE_LIST:
		if TypeCode(b.tag) != TYPE_LIST {
			return false
		}
		left, right := a.Elements(), b.Elements()
		if len(left) != len(right) {
			return false
		}
		for i := range left {
			if !PromotedEqual(left[i], right[i], base) {
				return false
			}
		}
		return true
	case TYPE_MAP:
		if TypeCode(b.tag) != TYPE_MAP || a.Len() != b.Len() {
			return false
		}
		left, right := a.mapPairsList(), b.mapPairsList()
		for i := range left {
			if !PromotedEqual(left[i][0], right[i][0], base) || !PromotedEqual(left[i][1], right[i][1], base) {
				return false
			}
		}
		return true
	}
	return false
}
