package store

import (
	"fmt"
	"math"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestObjectByteEstimateTracksReadDependencies(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Store) types.ErrorCode
		delta  int
	}{
		{"verb added", func(s *Store) types.ErrorCode {
			_, err := s.AddVerb(1, NewVerb([]string{"added", "alias"}, 0, VerbExecute, VerbArgs{}, nil))
			return err
		}, 32 + len("added alias") + 1},
		{"verb deleted", func(s *Store) types.ErrorCode {
			return s.DeleteVerb(1, "verb000")
		}, -(32 + len("verb000 alias000") + 1)},
		{"verb renamed", func(s *Store) types.ErrorCode {
			return s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"renamed", "longer-alias"})
		}, len("renamed longer-alias") - len("verb000 alias000")},
		{"property value changed", func(s *Store) types.ErrorCode {
			return s.DirectTxn().SetPropertyValue(1, "prop000", types.NewStr("longer"))
		}, len("longer") - len("old")},
		{"property added", func(s *Store) types.ErrorCode {
			return s.DirectTxn().DefineProperty(1, "added", NewProperty(types.NewInt(1), 0, PropRead, false, true))
		}, 32 + len("added") + 1 + 24 + 16},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := objectEstimateStore(t, 1)
			direct := s.DirectTxn()
			stale := s.BeginSnapshot(0)
			defer stale.Release()
			before, err := stale.ObjectByteEstimate(1)
			if err != types.E_NONE {
				t.Fatal(err)
			}
			if err := test.change(s); err != types.E_NONE {
				t.Fatal(err)
			}
			repeated, err := stale.ObjectByteEstimate(1)
			if err != types.E_NONE || repeated != before {
				t.Fatalf("repeated estimate = %d, %v; want %d", repeated, err, before)
			}
			// A dependent write to a different object forces read validation.
			if err := stale.SetPropertyValue(2, "guard", types.NewInt(int64(before))); err != types.E_NONE {
				t.Fatal(err)
			}
			fresh, err := direct.ObjectByteEstimate(1)
			if err != types.E_NONE || fresh-before != test.delta {
				t.Fatalf("estimate = %d (was %d), error %v, want delta %d", fresh, before, err, test.delta)
			}
			if err := stale.Commit(); err != types.E_INVARG || !stale.ValidationFailed() {
				t.Fatalf("commit after changing estimate = %v, want validation failure", err)
			}
		})
	}
}

func TestRenewalRebuildsObjectByteEstimateAndCarriesReads(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("estimated object changed=%t", changed), func(t *testing.T) {
			s := objectEstimateStore(t, 1)
			s.MarkHotProperty(2, "guard")
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			before, ec := tx.ObjectByteEstimate(1)
			mustOK(t, ec)
			if tx.meta == nil || tx.meta.objectEstimate.object == nil {
				t.Fatal("the original estimate did not populate the memo")
			}
			if changed {
				mustOK(t, s.DirectTxn().SetPropertyValue(1, "prop000", types.NewStr("longer")))
			}
			mustOK(t, s.DirectTxn().SetPropertyValue(2, "guard", types.NewInt(1)))
			_, ec, next := tx.FindPropertyRenewing(2, "guard")
			mustOK(t, ec)
			defer next.Release()
			if changed {
				if next != tx {
					t.Fatal("renewal crossed a change to the observed object estimate")
				}
				return
			}
			if next == tx {
				t.Fatal("renewal refused an unchanged object estimate")
			}
			if next.meta != nil && next.meta.objectEstimate.object != nil {
				t.Fatal("renewal carried the old object estimate memo")
			}
			got, ec := next.ObjectByteEstimate(1)
			if ec != types.E_NONE || got != before || next.meta == nil || next.meta.objectEstimate.object == nil {
				t.Fatalf("renewed estimate = %d (%v), want rebuilt estimate %d", got, ec, before)
			}
		})
	}
}

func TestObjectByteEstimateRefreshesAfterLocalChanges(t *testing.T) {
	s := objectEstimateStore(t, 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	check := func(want int) {
		t.Helper()
		for range 2 {
			got, code := tx.ObjectByteEstimate(1)
			if code != types.E_NONE || got != want {
				t.Fatalf("estimate = %d (%v), want %d", got, code, want)
			}
		}
	}
	before, code := tx.ObjectByteEstimate(1)
	mustOK(t, code)
	write := func(value string) {
		t.Helper()
		_, outcome, code, err := tx.WriteLocalProperty(1, "prop000", types.NewStr(value), func(PropertyView) error { return nil })
		if outcome != LocalWriteDone || code != types.E_NONE || err != nil {
			t.Fatalf("write local property = %v, %v, %v", outcome, code, err)
		}
	}
	write("longer")
	check(before + 3)
	if tx.cachedLocalProperty(1, "prop000") == nil {
		t.Fatal("expected the next write to update the existing slot in place")
	}
	write("short")
	check(before + 2)

	name, code := tx.ObjectName(1)
	mustOK(t, code)
	mustOK(t, tx.SetObjectName(1, name+"!"))
	check(before + 3)

	mustOK(t, s.SetVerbInfoByIndex(1, 0, 0, VerbExecute, []string{"verb000", "alias00"}))
	mustOK(t, tx.AdoptLiveVerbs(1))
	check(before + 2)
}

func TestObjectByteEstimatePreservesValueAccounting(t *testing.T) {
	waif := types.NewWaif(1, 0)
	nested := types.NewMap([][2]types.Value{{types.NewStr("µ"), types.NewList([]types.Value{types.NewInt(1), waif})}})
	for _, test := range []struct {
		name string
		v    types.Value
		want int
	}{
		{"clear", types.None, 16},
		{"integer", types.NewInt(5), 16},
		{"float", types.NewFloat(5.5), 24},
		{"UTF-8 string", types.NewStr("µ"), 19},
		{"object", types.NewObj(1), 16},
		{"anonymous object", types.NewAnon(1), 16},
		{"boolean", types.NewBool(true), 16},
		{"error", types.NewErr(types.E_INVARG), 16},
		{"empty list", types.NewEmptyList(), 16},
		{"empty map", types.NewEmptyMap(), 16},
		{"waif", waif, 80},
		{"nested values", types.NewList([]types.Value{nested, types.NewEmptyList()}), 275},
		{"wide integer keys", types.NewMap([][2]types.Value{
			{types.NewInt(0), types.NewInt(1)},
			{types.NewInt(1 << 32), types.NewInt(2)},
		}), 144},
		{"map key collision in traversal", types.NewMap([][2]types.Value{
			{types.NewFloat(1), types.NewInt(1)},
			{types.NewFloat(math.NaN()), types.NewInt(2)},
		}), 88},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := objectEstimateStore(t, 1)
			tx := s.DirectTxn()
			before, code := tx.ObjectByteEstimate(1)
			mustOK(t, code)
			mustOK(t, tx.SetPropertyValue(1, "prop000", test.v))
			got, code := tx.ObjectByteEstimate(1)
			mustOK(t, code)
			if want := before - 20 + test.want; got != want {
				t.Fatalf("object estimate = %d, want %d", got, want)
			}
		})
	}
}

func BenchmarkObjectByteEstimateNestedMap(b *testing.B) {
	s := objectEstimateStore(b, 10)
	pairs := make([][2]types.Value, 64)
	for i := range pairs {
		pairs[i] = [2]types.Value{
			types.NewInt(int64(i)),
			types.NewList([]types.Value{types.NewStr("nested"), types.NewFloat(1.5)}),
		}
	}
	tx := s.DirectTxn()
	if code := tx.SetPropertyValue(1, "prop000", types.NewMap(pairs)); code != types.E_NONE {
		b.Fatal(code)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, code := tx.ObjectByteEstimate(1); code != types.E_NONE {
			b.Fatal(code)
		}
	}
}

func BenchmarkObjectByteEstimate(b *testing.B) {
	s := objectEstimateStore(b, 64)
	tx := s.DirectTxn()
	for b.Loop() {
		if _, err := tx.ObjectByteEstimate(1); err != types.E_NONE {
			b.Fatal(err)
		}
	}
}

func objectEstimateStore(t testing.TB, count int) *Store {
	t.Helper()
	store := NewStore()
	for _, id := range []types.ObjID{1, 2} {
		if err := store.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	direct := store.DirectTxn()
	if err := direct.DefineProperty(2, "guard", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); err != types.E_NONE {
		t.Fatal(err)
	}
	for i := range count {
		names := []string{fmt.Sprintf("verb%03d", i), fmt.Sprintf("alias%03d", i)}
		if _, err := store.AddVerb(1, NewVerb(names, 0, VerbExecute, VerbArgs{}, nil)); err != types.E_NONE {
			t.Fatal(err)
		}
		prop := NewProperty(types.NewStr("old"), 0, PropRead|PropWrite, false, true)
		if err := direct.DefineProperty(1, fmt.Sprintf("prop%03d", i), prop); err != types.E_NONE {
			t.Fatal(err)
		}
	}
	return store
}
