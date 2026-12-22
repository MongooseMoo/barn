package format

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// runWorld is a store whose objects span several runs. WAIFs are shared
// between runs, nested in lists, maps and each other, and refer to themselves.
func runWorld(t *testing.T) *store.Store {
	t.Helper()
	s := store.NewStore()
	tx := s.DirectTxn()
	for i := range 5*objectRunSlots + 7 {
		if _, code := tx.CreateObject(nil, 0); code != types.E_NONE {
			t.Fatalf("create %d: %v", i, code)
		}
	}
	define := func(id types.ObjID, name string, value types.Value) {
		if code := tx.DefineProperty(id, name, store.NewProperty(value, 0, 0, false, true)); code != types.E_NONE {
			t.Fatalf("define #%d.%s: %v", id, name, code)
		}
	}
	define(0, ":peer", types.NewInt(0))
	define(0, ":label", types.NewStr(""))
	waifs := make([]types.Value, 9)
	for i := range waifs {
		waifs[i] = types.NewWaif(0, 0)
		s.RegisterWaif(0, waifs[i])
		waifs[i].SetProperty("label", types.NewStr(fmt.Sprintf("waif %d", i)))
	}
	for i, waif := range waifs {
		// waif 0 refers to itself, the others to a neighbor on either side.
		peer := waifs[i]
		if i > 0 {
			peer = types.NewList([]types.Value{waifs[(i+1)%len(waifs)], waifs[i-1]})
		}
		waif.SetProperty("peer", peer)
	}
	for id := types.ObjID(1); id < 5*objectRunSlots; id += 3 {
		waif := waifs[int(id)%len(waifs)]
		define(id, "direct", waif)
		define(id, "nested", types.NewMap([][2]types.Value{
			{types.NewStr("again"), types.NewList([]types.Value{waif, types.NewInt(int64(id)), waifs[3]})},
			{types.NewStr("text"), types.NewStr(strings.Repeat("x", int(id)*300))},
		}))
	}
	for _, id := range []types.ObjID{5, objectRunSlots - 1, objectRunSlots, 3 * objectRunSlots} {
		if _, code := tx.RecycleObject(id); code != types.E_NONE {
			t.Fatalf("recycle #%d: %v", id, code)
		}
	}
	return s
}

func TestObjectRunsMatchObjectsWrittenInOrder(t *testing.T) {
	snapshot := runWorld(t).Snapshot()

	var want bytes.Buffer
	inOrder := NewWriter(&want, snapshot)
	for id := types.ObjID(0); id <= snapshot.MaxObject; id++ {
		if err := inOrder.writeObjectSlot(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := inOrder.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(inOrder.waifIdentities) != 9 {
		t.Fatalf("the world defines %d WAIFs, want 9", len(inOrder.waifIdentities))
	}

	for _, workers := range []int{1, 2, 8} {
		var got bytes.Buffer
		w := NewWriter(&got, snapshot)
		if err := w.writeObjectSlots(snapshot.MaxObject, workers); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Errorf("%d workers wrote %d bytes that differ from the %d written in order", workers, got.Len(), want.Len())
		}
		if fmt.Sprint(w.waifIdentities) != fmt.Sprint(inOrder.waifIdentities) {
			t.Errorf("%d workers numbered the WAIFs differently", workers)
		}
	}
}

// A WAIF a task holds is defined in the tasks section, so every object run
// must refer to it.
func TestObjectRunsReferToWaifsDefinedBeforeThem(t *testing.T) {
	snapshot := runWorld(t).Snapshot()
	prop, ok := snapshot.Objects[1].Property("direct")
	if !ok {
		t.Fatal("#1.direct is missing")
	}
	snapshot.PendingFinalizations = []types.Value{prop.Value}

	var out bytes.Buffer
	if err := NewWriter(&out, snapshot).WriteDatabase(); err != nil {
		t.Fatal(err)
	}
	loaded, err := parseDatabaseWithWaifIdentities(bufio.NewReader(&out), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := loaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	again, _ := s.Snapshot().Objects[1].Property("direct")
	if got, want := again.Value.WaifIdentity(), loaded.PendingFinalizations[0].WaifIdentity(); got != want {
		t.Fatalf("#1.direct loaded as WAIF %v, the pending finalization as %v", got, want)
	}
}

type failingWriter struct{ left int }

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.left -= len(p); f.left < 0 {
		return 0, fmt.Errorf("disk full")
	}
	return len(p), nil
}

func TestObjectRunsReportErrors(t *testing.T) {
	snapshot := runWorld(t).Snapshot()
	if err := NewWriter(&failingWriter{left: 1 << 20}, snapshot).WriteDatabase(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("write to a full disk returned %v", err)
	}
	snapshot.Objects[2*objectRunSlots+1].Name = "two\nlines"
	if err := NewWriter(&bytes.Buffer{}, snapshot).WriteDatabase(); err == nil || !strings.Contains(err.Error(), "contains a newline") {
		t.Errorf("a name with a newline returned %v", err)
	}
}
