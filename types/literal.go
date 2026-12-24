package types

import (
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/internal/floattext"
)

// StringPrefix returns up to maxBytes bytes of the MOO literal representation.
// A byte limit can end in the middle of a UTF-8 rune.
func (v Value) StringPrefix(maxBytes int) string {
	return v.literalPrefix(maxBytes, false, nil)
}

// PublicLiteralPrefix returns up to maxBytes bytes of the toliteral() spelling.
// It hides anonymous object IDs and describes waifs by class and owner.
func (v Value) PublicLiteralPrefix(maxBytes int) string {
	return v.literalPrefix(maxBytes, true, nil)
}

// PublicLiteralWithClasses uses the caller's view for every nested WAIF.
func (v Value) PublicLiteralWithClasses(maxBytes int, class func(Value) ObjID) string {
	return v.literalPrefix(maxBytes, true, class)
}

func (v Value) literalPrefix(maxBytes int, public bool, class func(Value) ObjID) string {
	if maxBytes <= 0 {
		return ""
	}
	f := literalFormatter{limit: maxBytes, public: public, class: class}
	f.value(v)
	return f.text.String()
}

type literalFormatter struct {
	text   strings.Builder
	limit  int
	public bool
	class  func(Value) ObjID
}

func (f *literalFormatter) write(s string) bool {
	n := min(len(s), f.limit-f.text.Len())
	f.text.WriteString(s[:n])
	return f.text.Len() < f.limit
}

func (f *literalFormatter) writeBytes(s []byte) bool {
	n := min(len(s), f.limit-f.text.Len())
	f.text.Write(s[:n])
	return f.text.Len() < f.limit
}

func (f *literalFormatter) writeInt(prefix string, n int64) bool {
	var scratch [22]byte // A two-byte prefix and a signed 64-bit integer.
	digits := strconv.AppendInt(append(scratch[:0], prefix...), n, 10)
	return f.writeBytes(digits)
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
			if !f.public && item.IsNone() {
				f.write("0")
			} else {
				f.value(item)
			}
		}
		f.write("}")
	case TYPE_MAP:
		if f.write("[") {
			first := true
			v.VisitMapPairs(func(key, value Value) bool {
				if !first && !f.write(", ") {
					return false
				}
				first = false
				f.value(key)
				if !f.write(" -> ") {
					return false
				}
				f.value(value)
				return f.text.Len() < f.limit
			})
			f.write("]")
		}
	case TYPE_INT:
		f.writeInt("", v.Int())
	case TYPE_FLOAT:
		var scratch [32]byte
		f.writeBytes(floattext.Append(scratch[:0], v.Float()))
	case TYPE_OBJ:
		f.writeInt("#", int64(v.ID()))
	case TYPE_ANON:
		if f.public {
			f.write("*anonymous*")
		} else {
			f.writeInt("*#", int64(v.ID()))
		}
	case TYPE_WAIF:
		if !f.public {
			f.write(v.String())
			return
		}
		class := v.Class()
		if f.class != nil {
			class = f.class(v)
		}
		if f.write("[[class = ") && f.writeInt("#", int64(class)) &&
			f.write(", owner = ") && f.writeInt("#", int64(v.Owner())) {
			f.write("]]")
		}
	case tagUnbound:
		// Toast's unparse_value spelling of TYPE_NONE.
		f.write(">>Unknown value<<")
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
