package format

import (
	"bufio"
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// toastNewlineList is the property value {"x" + chr(10) + "y", "plain",
// chr(10), chr(10) + chr(10), ""} as Toast's dump_database() writes it: a
// string holding a newline is type 127, its byte length, then the bytes and a
// newline; other strings keep type 2 and one line.
const toastNewlineList = "4\n5\n127\n3\nx\ny\n2\nplain\n127\n1\n\n\n127\n2\n\n\n\n2\n\n"

func newlineListValue() types.Value {
	return types.NewList([]types.Value{
		types.NewStr("x\ny"), types.NewStr("plain"), types.NewStr("\n"), types.NewStr("\n\n"), types.NewStr(""),
	})
}

func TestCountedStringMatchesToastBytes(t *testing.T) {
	var output bytes.Buffer
	writer := NewWriter(&output, store.Snapshot{})
	if err := writer.writeValue(newlineListValue()); err != nil {
		t.Fatalf("write value: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != toastNewlineList {
		t.Fatalf("written bytes = %q, want %q", got, toastNewlineList)
	}

	r := bufio.NewReader(strings.NewReader(toastNewlineList + "0\n7\n"))
	database := &Database{Version: 17}
	value, err := database.readValue(r)
	if err != nil {
		t.Fatalf("read value: %v", err)
	}
	if !value.Equal(newlineListValue()) {
		t.Fatalf("read value = %v", value)
	}
	// The reader stops exactly after the record.
	if next, err := database.readValue(r); err != nil || !next.Equal(types.NewInt(7)) {
		t.Fatalf("next value = %v, %v", next, err)
	}
}

func TestCountedStringRejectsBadFraming(t *testing.T) {
	for name, text := range map[string]string{
		"negative length": "127\n-1\n",
		"short":           "127\n5\nab\n",
		"no newline":      "127\n2\nabc\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := (&Database{Version: 17}).readValue(bufio.NewReader(strings.NewReader(text))); err == nil {
				t.Fatal("read succeeded")
			}
		})
	}
}

// The record that stopped a live checkpoint from loading: a suspended
// activation whose rt_env holds a string ending in a newline, before the
// command variables.
func TestToastFrameWithCountedStringLocal(t *testing.T) {
	activation := `language version 17
return args;
.
3 variables
args
4
1
127
7
line 1
` + `
argstr
2

dobj
1
-1
0 rt_stack slots in use
0
-111
1
1
1
1
1
1 -7 -8 1 -9 1 1 -10 1
No
More
Parse
Infos
test_verb
test_verb
6
0 0 0
`
	frame, _, err := (&Database{Version: 17}).readVMFrame(bufio.NewReader(strings.NewReader(activation)))
	if err != nil {
		t.Fatalf("readVMFrame: %v", err)
	}
	want := map[string]types.Value{
		"args":   types.NewList([]types.Value{types.NewStr("line 1\n")}),
		"argstr": types.NewStr(""),
		"dobj":   types.NewObj(-1),
	}
	for slot, name := range frame.Program.VarNames {
		if !frame.Locals[slot].Equal(want[name]) {
			t.Errorf("local %s = %v, want %v", name, frame.Locals[slot], want[name])
		}
	}
}

// A checkpoint holding newline strings in a property value loads back with the
// same value.
func TestCheckpointRoundTripsNewlineStrings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	objectStore := store.NewStore()
	if err := objectStore.Add(store.NewObjectBuilder(0).Build()); err != nil {
		t.Fatal(err)
	}
	txn := objectStore.DirectTxn()
	if code := txn.DefineProperty(0, "text", store.NewProperty(newlineListValue(), 0, store.PropRead, false, true)); code != types.E_NONE {
		t.Fatalf("define property: %v", code)
	}
	if err := WriteCheckpoint(path, objectStore, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	database, err := LoadDatabase(path + ".new")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	loaded, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	value, code := loaded.DirectTxn().PropertyValue(0, "text")
	if code != types.E_NONE || !value.Equal(newlineListValue()) {
		t.Fatalf("loaded property = %v, %v", value, code)
	}
}
