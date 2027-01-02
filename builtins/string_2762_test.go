package builtins

import "testing"

func TestQuotedClassPercent(t *testing.T) {
	if _, err := cachedMOOPattern("%\\[^]%b]%x", false, false); err == nil {
		t.Fatal("a quoted opening bracket does not quote the following caret")
	}
	for _, body := range []string{"a%w", "%%", "]%a", "%"} {
		pattern := "%\\[" + body + "]%x"
		re, err := cachedMOOPattern(pattern, false, false)
		if err != nil {
			t.Fatal(err)
		}
		subject := "[" + body + "]x"
		loc, err := re.find(subject)
		if err != nil || len(loc) != 2 || loc[0] != 0 || loc[1] != len(subject) {
			t.Errorf("%q on %q: %v, %v", pattern, subject, loc, err)
		}
	}
}
