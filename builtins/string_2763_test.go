package builtins

import "testing"

func TestFoldedClassIntervals(t *testing.T) {
	for _, end := range []byte{91, 96, 'a', 'm', 'z'} {
		for _, neg := range []string{"", "^"} {
			re, err := cachedMOOPattern("["+neg+"@-"+string(end)+"]", false, false)
			if err != nil {
				t.Fatal(err)
			}
			for b := byte(32); b < 127; b++ {
				fold := b
				if fold >= 'A' && fold <= 'Z' {
					fold += 'a' - 'A'
				}
				want := (fold >= '@' && fold <= end) != (neg != "")
				if re.MatchString(string(b)) != want {
					t.Fatalf("%s on %q, want %v", re, b, want)
				}
			}
		}
	}
}
