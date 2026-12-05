package types

import "strings"

// StringPrefix returns up to maxBytes bytes of the MOO literal representation.
// A byte limit can end in the middle of a UTF-8 rune.
func (v Value) StringPrefix(maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	f := literalFormatter{limit: maxBytes}
	f.value(v)
	return f.text.String()
}

type literalFormatter struct {
	text  strings.Builder
	limit int
}

func (f *literalFormatter) write(s string) bool {
	n := min(len(s), f.limit-f.text.Len())
	f.text.WriteString(s[:n])
	return f.text.Len() < f.limit
}

func (f *literalFormatter) value(v Value) {
	if f.text.Len() == f.limit {
		return
	}
	switch TypeCode(v.tag) {
	case TYPE_STR:
		f.quoted(v.Str())
	case TYPE_LIST:
		f.write("{")
		for i, item := range v.sliceList().elements {
			if f.text.Len() == f.limit {
				return
			}
			if i > 0 && !f.write(", ") {
				return
			}
			if item.IsNone() {
				f.write("0")
			} else {
				f.value(item)
			}
		}
		f.write("}")
	case TYPE_MAP:
		if f.write("[") {
			first := true
			f.mapEntries(v.mapToastRoot(), &first)
			f.write("]")
		}
	default:
		f.write(v.String())
	}
}

// Toast escapes only quotes and backslashes in a MOO string literal. All
// other bytes pass through unchanged, including control and high bytes.
func (f *literalFormatter) quoted(s string) {
	if !f.write(`"`) {
		return
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b == '"' || b == '\\') && !f.write(`\`) {
			return
		}
		f.text.WriteByte(b)
		if f.text.Len() == f.limit {
			return
		}
	}
	f.write(`"`)
}

// Map literals follow the same in-order traversal as Pairs.
func (f *literalFormatter) mapEntries(node *toastLookupNode, first *bool) {
	if node == nil || f.text.Len() == f.limit {
		return
	}
	f.mapEntries(node.link[0], first)
	if !*first && !f.write(", ") {
		return
	}
	*first = false
	f.value(node.entry.key)
	if f.write(" -> ") {
		f.value(node.entry.val)
		f.mapEntries(node.link[1], first)
	}
}
