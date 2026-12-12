package format

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func writerLines(t *testing.T, write func(*Writer) error) string {
	t.Helper()
	var out bytes.Buffer
	w := &Writer{w: bufio.NewWriterSize(&out, 16)}
	if err := write(w); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The writer's float line must stay byte-identical to fmt's %.19g. MOO floats
// are finite and the writer refuses NaN and infinities
// (TestCheckpointFormatFiniteFloats), so only finite values are compared.
func TestWriteFloatMatchesFormatG19(t *testing.T) {
	values := []float64{
		0, math.Copysign(0, -1), 1, -1, 0.1, 1.0 / 3, 2.5, 1e-5, 1e-4, 123456789,
		1e18, 1e19, 1e20, 1234567890123456789, 12345678901234567890, 1e100, -1e-100,
		math.MaxFloat64, math.SmallestNonzeroFloat64, -math.MaxFloat64, 5e-324,
	}
	random := rand.New(rand.NewSource(1293))
	for range 20000 {
		values = append(values, math.Float64frombits(random.Uint64()), random.NormFloat64()*math.Pow(10, float64(random.Intn(40)-20)))
	}
	for _, f := range values {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		got := writerLines(t, func(w *Writer) error { return w.writeFloat(f) })
		if want := fmt.Sprintf("%.19g\n", f); got != want {
			t.Fatalf("writeFloat(%v) = %q, want %q", f, got, want)
		}
	}
}

func TestWriteVerbNameLinesPreserveSpacing(t *testing.T) {
	for _, name := range []string{"", "look", "l*ook   examine  ", "\tlook \t", "scan\r", strings.Repeat("n", 40) + " é"} {
		if got, want := writerLines(t, func(w *Writer) error { return w.writeDBString(name) }), name+"\n"; got != want {
			t.Fatalf("verb names %q = %q, want %q", name, got, want)
		}
	}
}

func TestWriteObjectLinesMatchFormat(t *testing.T) {
	for _, id := range []types.ObjID{0, 7, -1, 123456, math.MaxInt64, math.MinInt64} {
		if got, want := writerLines(t, func(w *Writer) error { return w.writeIntLine("# ", int64(id), " recycled") }), fmt.Sprintf("# %d recycled\n", id); got != want {
			t.Fatalf("recycled line %q, want %q", got, want)
		}
		if got, want := writerLines(t, func(w *Writer) error { return w.writeIntLine("#", int64(id), "") }), fmt.Sprintf("#%d\n", id); got != want {
			t.Fatalf("object line %q, want %q", got, want)
		}
		for _, idx := range []int{0, 3, 1000} {
			if got, want := writerLines(t, func(w *Writer) error { return w.writeVerbLocation(id, idx) }), fmt.Sprintf("#%d:%d\n", id, idx); got != want {
				t.Fatalf("verb location %q, want %q", got, want)
			}
		}
	}
}
