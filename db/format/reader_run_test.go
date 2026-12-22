package format

import (
	"bufio"
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// objectsSection is the text of an objects section several runs long, its
// object count and the identities of its WAIFs. WAIFs are referred to from
// runs after the one that defines them, nest and refer to themselves.
func objectsSection(t *testing.T, objects, padding int) (string, int, []types.WaifIdentity) {
	t.Helper()
	s := store.NewStore()
	tx := s.DirectTxn()
	for i := range objects {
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
	waifs := make([]types.Value, 7)
	for i := range waifs {
		waifs[i] = types.NewWaif(0, 0)
		s.RegisterWaif(0, waifs[i])
	}
	for i, waif := range waifs {
		waif.SetProperty("peer", types.NewList([]types.Value{waifs[i], waifs[(i+1)%len(waifs)]}))
	}
	for id := types.ObjID(1); int(id) < objects; id++ {
		define(id, "text", types.NewStr(fmt.Sprintf("%d%s", id%5, strings.Repeat("x", padding))))
		define(id, "mixed", types.NewMap([][2]types.Value{
			{types.NewStr("waif"), types.NewList([]types.Value{waifs[int(id)%len(waifs)], types.NewObj(id)})},
			{types.NewStr("float"), types.NewFloat(1.5)},
			{types.NewStr("bool"), types.NewBool(true)},
			{types.NewStr("error"), types.NewErr(types.E_PERM)},
		}))
	}
	verb := store.NewVerb([]string{"look"}, 0, 0, store.VerbArgs{This: "none", Prep: "none", That: "none"}, nil)
	if _, code := s.AddVerb(2, verb); code != types.E_NONE {
		t.Fatal(code)
	}
	if _, code := tx.RecycleObject(types.ObjID(objects / 2)); code != types.E_NONE {
		t.Fatal(code)
	}

	var out bytes.Buffer
	w := NewWriter(&out, s.Snapshot())
	if err := w.writeObjects(); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(out.String(), "\n") // the count
	return text, objects, w.waifIdentities
}

// readSection reads an objects section and returns the world it holds, written
// out again, and what follows the section.
func readSection(text string, count, workers int, identities []types.WaifIdentity) (world, rest string, err error) {
	database := &Database{Version: 17, Objects: make(map[types.ObjID]*store.ObjectBuilder), waifIdentities: identities}
	r, err := database.readObjectSlots(bufio.NewReader(strings.NewReader(text+"the rest\n")), count, workers)
	if err != nil {
		return "", "", err
	}
	if rest, err = r.ReadString('\n'); err != nil {
		return "", "", err
	}
	repairs := fmt.Sprint(database.startupRepairLogs, database.RecycledObjs, database.loadedWaifCount)
	database.resolvePropertyNames()
	database.resolveWaifProperties()
	s, err := database.NewStoreFromDatabase()
	if err != nil {
		return "", "", err
	}
	var out bytes.Buffer
	if err := NewWriter(&out, s.Snapshot()).WriteDatabase(); err != nil {
		return "", "", err
	}
	return repairs + "\n" + out.String(), rest, nil
}

func TestReadRunsMatchObjectsReadInOrder(t *testing.T) {
	text, count, identities := objectsSection(t, 400, 4000)
	if len(text) < 4*readRunBytes {
		t.Fatalf("the section is %d bytes, too short for several runs", len(text))
	}
	want, _, err := readSection(text, count, 1, identities)
	if err != nil {
		t.Fatal(err)
	}
	for _, workers := range []int{2, 8} {
		got, rest, err := readSection(text, count, workers, identities)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%d workers read a different world", workers)
		}
		if rest != "the rest\n" {
			t.Errorf("%d workers left %q after the section", workers, rest)
		}
	}
}

// Damaged text must be reported, or repaired, exactly as reading in order does.
func TestReadRunsTreatDamageAsReadingInOrderDoes(t *testing.T) {
	compare := func(t *testing.T, text string, count int, identities []types.WaifIdentity) bool {
		t.Helper()
		want, wantRest, wantErr := readSection(text, count, 1, identities)
		got, gotRest, gotErr := readSection(text, count, 4, identities)
		if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
			t.Fatalf("error %v, in order %v", gotErr, wantErr)
		}
		if got != want || gotRest != wantRest {
			t.Fatal("read a different world")
		}
		return wantErr != nil
	}
	random := rand.New(rand.NewPCG(1, 2))
	replacements := []string{"", "-1", "0", "1", "2", "4", "5", "10", "13", "99", " 3 ", "+1", "c 0", "r 0", "r 6", "r 900", "#1", "# 3 recycled", ".", "9999999999999999999999", "text"}
	for _, world := range []struct{ objects, padding, mutations int }{{12, 1, 2500}, {400, 4000, 60}} {
		text, count, identities := objectsSection(t, world.objects, world.padding)
		lines := strings.SplitAfter(text, "\n")
		failed := 0
		for range world.mutations {
			at := random.IntN(len(lines) - 1)
			line := lines[at]
			switch random.IntN(3) {
			case 0:
				lines[at] = "" // removed
			case 1:
				lines[at] = line + line
			default:
				lines[at] = replacements[random.IntN(len(replacements))] + "\n"
			}
			t.Run(fmt.Sprintf("%d objects, line %d %q", world.objects, at, lines[at][:min(20, len(lines[at]))]), func(t *testing.T) {
				if compare(t, strings.Join(lines, ""), count, identities) {
					failed++
				}
			})
			lines[at] = line
		}
		if failed == 0 || failed == world.mutations {
			t.Errorf("%d of %d damaged sections of %d objects failed to load; want some of each", failed, world.mutations, world.objects)
		}
		for range 20 {
			compare(t, text[:random.IntN(len(text))], count, identities)
		}
	}
}
