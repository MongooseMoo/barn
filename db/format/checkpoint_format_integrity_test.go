package format

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCheckpointFormatVerbSourceFraming(t *testing.T) {
	object := &store.SnapshotObject{ID: 7, VerbList: []store.VerbView{
		{HasProgram: true, Code: []string{".y = 1;", ".\r", "return 2;"}},
		{HasProgram: true, Code: []string{"return 3;"}},
	}}
	var output bytes.Buffer
	writer := NewWriter(&output, store.Snapshot{AllObjects: []*store.SnapshotObject{object}})
	if err := writer.writeVerbCodeSections(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	const want = "2\n#7:0\n .y = 1;\n .\nreturn 2;\n.\n#7:1\nreturn 3;\n.\n"
	if got := output.String(); got != want {
		t.Fatalf("verb section = %q, want %q", got, want)
	}
}

func TestCheckpointFormatRejectsLineBreaks(t *testing.T) {
	for _, text := range []string{"one\ntwo", "one\n"} {
		t.Run(fmt.Sprintf("%q", text), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "checkpoint.db")
			objectStore := store.NewStore()
			if err := objectStore.Add(store.NewObjectBuilder(0).Build()); err != nil {
				t.Fatal(err)
			}
			txn := objectStore.DirectTxn()
			if code := txn.DefineProperty(0, "text", store.NewProperty(types.NewStr("previous"), 0, store.PropRead, false, true)); code != types.E_NONE {
				t.Fatalf("define property: %v", code)
			}
			if err := WriteCheckpoint(path, objectStore, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			previous, err := os.ReadFile(path + ".new")
			if err != nil {
				t.Fatal(err)
			}
			if code := txn.SetPropertyValue(0, "text", types.NewStr(text)); code != types.E_NONE {
				t.Fatalf("set property: %v", code)
			}
			if err := WriteCheckpoint(path, objectStore, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "contains a newline") {
				t.Fatalf("write checkpoint: %v", err)
			}
			current, err := os.ReadFile(path + ".new")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(current, previous) {
				t.Fatal("failed serialization replaced the previous checkpoint")
			}
		})
	}
}

func TestCheckpointStringPreservesTrailingCarriageReturns(t *testing.T) {
	const want = "hello\r\r"
	database := &Database{Version: 17}
	value, err := database.readValue(bufio.NewReader(strings.NewReader("2\nhello\r\r\n")))
	if err != nil || value.Str() != want {
		t.Errorf("read string = %q, %v, want %q", value.Str(), err, want)
	}

	var output bytes.Buffer
	writer := NewWriter(&output, store.Snapshot{})
	if err := writer.writeValue(types.NewStr(want)); err != nil {
		t.Fatalf("write string: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "2\nhello\r\r\n" {
		t.Fatalf("checkpoint string bytes = %q", got)
	}
}

// A MOO float can be non-finite: Toast's simplex_noise({3e+300}) returns
// inf.0, and Toast checkpoints a suspended task or property holding it. Toast
// writes such a float with printf %.19g (glibc's inf, -inf, nan, -nan) and
// reads it back with strtod, so both directions must accept those spellings.
func TestCheckpointFormatNonFiniteFloats(t *testing.T) {
	database := &Database{Version: 17}
	for _, tc := range []struct {
		value float64
		text  string
	}{
		{math.Inf(1), "inf"},
		{math.Inf(-1), "-inf"},
		{math.NaN(), "nan"},
		{math.Copysign(math.NaN(), -1), "-nan"},
		{1.25, "1.25"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			var out bytes.Buffer
			writer := NewWriter(&out, store.Snapshot{})
			if err := writer.writeValue(types.NewFloat(tc.value)); err != nil {
				t.Fatalf("write float: %v", err)
			}
			if err := writer.w.Flush(); err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("%d\n%s\n", TypeFloat, tc.text)
			if out.String() != want {
				t.Fatalf("wrote %q, want %q", out.String(), want)
			}
			value, err := database.readValue(bufio.NewReader(strings.NewReader(want)))
			if err != nil {
				t.Fatalf("read float: %v", err)
			}
			got := value.Float()
			same := got == tc.value || (math.IsNaN(got) && math.IsNaN(tc.value))
			if !same || math.Signbit(got) != math.Signbit(tc.value) {
				t.Fatalf("read %q = %v, want %v", want, got, tc.value)
			}
		})
	}
}

func TestCheckpointFormatValueNesting(t *testing.T) {
	const list = "4\n1\n"
	for _, tc := range []struct {
		name, child string
		outerLists  int
		tooDeep     bool
	}{
		{"at limit", "0\n42\n", maxCheckpointNesting, false},
		{"list child", list + "0\n42\n", maxCheckpointNesting, true},
		{"map key", "10\n1\n0\n1\n0\n2\n", maxCheckpointNesting, true},
		{"map value", "10\n1\n0\n1\n" + list + "0\n42\n", maxCheckpointNesting - 1, true},
		{"waif property", "13\nc 0\n1\n2\n1\n0\n0\n42\n-1\n.\n", maxCheckpointNesting, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := &Database{Version: 17}
			r := bufio.NewReader(strings.NewReader(strings.Repeat(list, tc.outerLists) + tc.child))
			_, err := database.readValue(r)
			if tc.tooDeep {
				if err == nil || !strings.Contains(err.Error(), "checkpoint value nesting exceeds") {
					t.Fatalf("read nested value: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}

	writer := NewWriter(&bytes.Buffer{}, store.Snapshot{})
	value := types.NewInt(42)
	for range maxCheckpointNesting {
		value = types.NewList([]types.Value{value})
	}
	if err := writer.writeValue(value); err != nil {
		t.Fatal(err)
	}
	if err := writer.writeValue(types.NewList([]types.Value{value})); err == nil || !strings.Contains(err.Error(), "checkpoint value nesting exceeds") {
		t.Fatalf("write nested value: %v", err)
	}
}

func TestCheckpointFormatBuiltinNesting(t *testing.T) {
	const prefix = "bf_call_function data: fname = "
	for _, depth := range []int{maxCheckpointNesting, maxCheckpointNesting + 1} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			input := "call_function\n" + strings.Repeat(prefix+"call_function\n", depth-1) + prefix + "move\nstate\n"
			database := &Database{Version: 17}
			_, err := database.readNativeBuiltin(bufio.NewReader(strings.NewReader(input)))
			if depth == maxCheckpointNesting {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "checkpoint builtin nesting exceeds") {
				t.Fatalf("read nested builtin: %v", err)
			}
			saved := &task.NativeBuiltinSnapshot{Name: "move", State: "state"}
			for range depth {
				saved = &task.NativeBuiltinSnapshot{Name: "call_function", State: prefix + saved.Name, Inner: saved}
			}
			writer := NewWriter(&bytes.Buffer{}, store.Snapshot{})
			err = writer.writeNativeBuiltinData(saved, 0)
			if (err != nil) != (depth > maxCheckpointNesting) {
				t.Fatalf("write nested builtin: %v", err)
			}
		})
	}
}
