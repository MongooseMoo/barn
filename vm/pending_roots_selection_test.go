package vm

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestPendingFinalizationValueSelectionBoundary(t *testing.T) {
	waif := types.NewWaif(1, 1)
	alias := types.NewWaifWithIdentity(1, 1, waif.WaifIdentity())
	anon := types.NewAnon(42)
	for _, tc := range []struct {
		name  string
		value types.Value
	}{
		{"waif", waif},
		{"anonymous", anon},
		{"list", types.NewList([]types.Value{alias, anon, waif})},
		{"map", types.NewMap([][2]types.Value{{types.NewStr("waif"), waif}, {types.NewStr("anon"), anon}})},
		{"plain", types.NewObj(42)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			direct := CollectDirectFinalizationRoots(&VM{Frames: []*StackFrame{{Locals: []types.Value{tc.value}}}})
			var want []types.Value
			for id := range direct.AnonRefs {
				want = append(want, types.NewAnon(id))
			}
			want = append(want, direct.Waifs...)
			got := &VM{}
			for range 3 {
				got.collectPendingFinalizationsFromValue(tc.value)
			}
			assertValuesEqual(t, "PendingFinalizations", got.PendingFinalizations, want)
		})
	}
}

// Many distinct WAIFs, each repeated, cross directWaifRoots' index threshold.
// Every path keeps first-seen order and drops identity duplicates.
func TestPendingFinalizationManyWaifs(t *testing.T) {
	for _, count := range []int{1, directWaifIndexThreshold, directWaifIndexThreshold + 1, 300} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			distinct := make([]types.Value, count)
			for i := range distinct {
				distinct[i] = types.NewWaif(1, 1)
			}
			elements := append([]types.Value(nil), distinct...)
			for i := len(distinct) - 1; i >= 0; i-- {
				elements = append(elements, types.NewWaifWithIdentity(1, 1, distinct[i].WaifIdentity()))
			}
			elements = append(elements, types.NewAnon(7))
			list := types.NewList(elements)
			// Each collection's anonymous refs precede its WAIFs.
			want := append([]types.Value{types.NewAnon(7)}, distinct...)

			scratchVM := &VM{}
			refs := make(map[types.ObjID]struct{})
			var collected []types.Value
			scratchVM.collectPendingFinalizationRoots(list, refs, &collected)
			assertValuesEqual(t, "scratch WAIFs", collected, distinct)
			scratchVM.appendPendingFinalizationRoots(refs, collected)
			collected = collected[:0]
			scratchVM.collectPendingFinalizationRoots(list, refs, &collected)
			assertValuesEqual(t, "scratch already-recorded WAIFs", collected, nil)

			byValue := &VM{}
			byValue.collectPendingFinalizationsFromValue(list)
			byValue.collectPendingFinalizationsFromValue(list)
			assertValuesEqual(t, "value PendingFinalizations", byValue.PendingFinalizations, want)
			assertValuesEqual(t, "value PendingWaifs", byValue.PendingWaifs, distinct)
			assertValuesEqual(t, "drained PendingWaifs", byValue.TakePendingWaifs(), distinct)
			byValue.collectPendingFinalizationsFromValue(list)
			assertValuesEqual(t, "restored PendingWaifs", byValue.PendingWaifs, distinct)
			assertValuesEqual(t, "retained PendingFinalizations", byValue.PendingFinalizations, want)
			byValue.TakePendingFinalizationValues()
			byValue.collectPendingFinalizationsFromValue(list)
			assertValuesEqual(t, "retained PendingWaifs", byValue.PendingWaifs, distinct)
			assertValuesEqual(t, "restored PendingFinalizations", byValue.PendingFinalizations, want)

			byFrame := &VM{}
			byFrame.collectPendingFinalizationsFromFrame(&StackFrame{Locals: []types.Value{list, distinct[0]}})
			assertValuesEqual(t, "frame PendingFinalizations", byFrame.PendingFinalizations, want)
			assertValuesEqual(t, "frame PendingWaifs", byFrame.PendingWaifs, distinct)

			direct := CollectDirectFinalizationRoots(&VM{Frames: []*StackFrame{{Locals: []types.Value{list, distinct[count-1]}}}})
			assertValuesEqual(t, "direct Waifs", direct.Waifs, distinct)
			if len(direct.AnonRefs) != 1 {
				t.Fatalf("direct AnonRefs=%v", direct.AnonRefs)
			}
		})
	}
}

func assertValuesEqual(t *testing.T, label string, got, want []types.Value) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s count=%d want %d", label, len(got), len(want))
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("%s[%d]=%v want %v", label, i, got[i], want[i])
		}
	}
}
