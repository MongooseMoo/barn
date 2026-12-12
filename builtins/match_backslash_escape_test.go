package builtins

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's pattern translation forwards "%\" as a bare backslash, which its
// regex compiler reads as quoting the first character the rest of the pattern
// translates to (issue #2144). Expected values are from the ToastStunt oracle.
func TestMatchPercentBackslashQuotesNextTranslation(t *testing.T) {
	const invalid, none = -1, 0
	cases := []struct {
		subject, pattern string
		start, end       int64 // start invalid: E_INVARG; start none: no match
	}{
		// The nightly fuzz input's pattern: "%\" quotes the second backslash's
		// translation "\\", leaving its last backslash with nothing to quote.
		{` a "%1`, `%\\`, invalid, 0},
		{`a\b`, `%\\`, invalid, 0},
		{`a\b`, `%\\b`, 2, 2},
		{`a\(b)`, `%\\(b%)`, none, 0},
		{`x(ab)`, `%\(ab%)`, 3, 4},
		{`abab`, `%(ab%)%\1`, 1, 4},
		{`a.b`, `a%\.b`, 1, 3},
		{`axb`, `a%\.b`, none, 0},
		{`abc`, "%\\`a", 1, 1},
		{`abc`, "%\\`b", none, 0},
		{`abc`, `c%\'`, 3, 3},
		{`abc`, `b%\'`, none, 0},
		{`a\b`, `a%\%\b`, 1, 3},
		{`a\.b`, `a%\%.b`, 1, 4},
		{`a\xb`, `a%\%.b`, 1, 4},
		{`a%b`, `a%\%%b`, 1, 3},
		{`aqb`, `a%\qb`, 1, 3},
		{`a\b`, `a%\%\`, 1, 2},
		{`a\x`, `a%\%`, invalid, 0},
		{`a|b`, `a%\|b`, 1, 1},
		{`b`, `a%\|b`, 1, 1},
		{`a w`, `%\w`, 1, 1},
		{`a\\b`, `a%\\\b`, 1, 3},
		{`a\\`, `a%\\\`, invalid, 0},
		{`a[b`, `a%\[b`, invalid, 0},
		{`a\*`, `%\\*`, 2, 3},
		{`aa`, `a%\*`, none, 0},
	}
	for _, c := range cases {
		r := builtinMatch(nil, []types.Value{types.NewStr(c.subject), types.NewStr(c.pattern)})
		if c.start == invalid {
			if r.Flow != types.FlowException || r.Error != types.E_INVARG {
				t.Errorf("match(%q, %q) = %+v, want E_INVARG", c.subject, c.pattern, r)
			}
			continue
		}
		if r.Flow == types.FlowException {
			t.Errorf("match(%q, %q) raised %v", c.subject, c.pattern, r.Error)
			continue
		}
		list := r.Val
		if list.Type() != types.TYPE_LIST {
			t.Errorf("match(%q, %q) = %v, want a list", c.subject, c.pattern, r.Val)
			continue
		}
		if c.start == none {
			if list.Len() != 0 {
				t.Errorf("match(%q, %q) = %v, want {}", c.subject, c.pattern, r.Val)
			}
			continue
		}
		if list.Len() != 4 || list.Get(1).Int() != c.start || list.Get(2).Int() != c.end {
			t.Errorf("match(%q, %q) = %v, want {%d, %d, ...}", c.subject, c.pattern, r.Val, c.start, c.end)
		}
	}
}
