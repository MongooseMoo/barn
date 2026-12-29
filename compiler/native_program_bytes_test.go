package compiler_test

import (
	"testing"

	"github.com/MongooseMoo/barn/compiler"
)

// The sizes are what Toast 2.8.0_7 adds to object_bytes() for the program. The
// conformance suite's object_bytes_sizes.yaml holds the full table; these are
// the cases it cannot reach through a connection.
func TestNativeProgramBytesMatchesToast(t *testing.T) {
	for _, test := range []struct {
		name    string
		source  []string
		version int
		want    int
	}{
		{"empty", nil, 17, 428},
		{"current version", []string{"return 1;"}, 17, 430},
		{"format 4 predefines 18 variables", []string{"return 1;"}, 4, 352},
		{"UTF-8 literal", []string{"return \"µ\";"}, 17, 450},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := compiler.NativeProgramBytes(test.source, test.version)
			if err != nil || got != test.want {
				t.Fatalf("NativeProgramBytes = %d, %v; want %d", got, err, test.want)
			}
		})
	}
	if _, err := compiler.NativeProgramBytes([]string{"return ("}, 17); err == nil {
		t.Fatal("source that does not parse has a size")
	}
}
