package types

import (
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
)

func TestIndexedListSingleInteger(t *testing.T) {
	for _, n := range []int{128, 256, 2048} {
		values := make([]Value, n)
		warm := NewEmptyList()
		for i := range values {
			values[i] = NewInt(int64(i + 1))
			warm = warm.Append(values[i])
		}
		for _, base := range []Value{NewList(values), warm} {
			for _, at := range []int{1, n} {
				old := base.Get(at)
				if base.Set(at, old) != base {
					t.Fatal("no-op changed storage")
				}
				first := base.Set(at, NewInt(-1))
				last := first
				for i := int64(1); i <= 200; i++ {
					last = last.Set(at, NewInt(-i))
					if last.n == 0 {
						t.Fatalf("length %d: integer edit copied the dense list", n)
					}
					x := last.indexedList()
					if x.base != base.denseList() || x.slot != at || x.replacements != NewInt(-i) ||
						x.edited != at || x.materialized.Load() != nil {
						t.Fatalf("length %d, edit %d: expected one direct replacement", n, i)
					}
				}
				if last.Set(at, old) != base || first.Get(at) != NewInt(-1) || base.Get(at) != old {
					t.Fatal("lost an alias or failed to restore the original base")
				}
			}
		}
	}
}

func TestIndexedListIntegerTransitions(t *testing.T) {
	base := NewList(make([]Value, 256))
	list := base
	for i := 1; i <= 32; i++ {
		list = list.Set(i, NewInt(int64(i)))
		if list.n == 0 || list.indexedList().base != base.denseList() || list.indexedList().materialized.Load() != nil {
			t.Fatalf("edit %d lost the shared base", i)
		}
	}
	if base.denseList().byteSize.Load() != 0 {
		t.Fatal("integer edits forced byte sizing")
	}
	all := list
	for i := 1; i <= 32; i++ {
		list = list.Set(i, NewInt(0))
		if i == 32 {
			if list != base {
				t.Fatal("last restore did not return the base")
			}
			break
		}
		x := list.indexedList()
		if x.base != base.denseList() || x.edited != i || x.materialized.Load() != nil {
			t.Fatalf("restore %d lost base or witness", i)
		}
		if i == 31 {
			if x.slot != 32 || x.replacements != NewInt(32) {
				t.Fatal("last surviving entry was not unboxed")
			}
		} else if x.slot != 0 || x.replacements.Len() != 32-i || x.replacements.mapHasToastRoot() {
			t.Fatalf("restore %d built an ordered tree or lost replacements", i)
		}
	}
	for _, source := range []Value{base, base.Set(1, NewInt(1)), all} {
		for pass := range 2 {
			items := source.CopyElements()
			if source.n != 0 && pass == 0 && source.indexedList().materialized.Load() != nil {
				t.Fatal("private copy populated the shared cache")
			}
			if !slices.Equal(items, source.Elements()) {
				t.Fatal("private copy lost edits")
			}
			items[0] = NewInt(-1)
			if source.Get(1) == items[0] {
				t.Fatal("private copy shares writable storage")
			}
		}
	}
}

func TestIndexedListBranchHistory(t *testing.T) {
	// Keep a dense reference version per branch. No reference update calls Set.
	values := []Value{NewInt(0), NewInt(-1), NewInt(math.MinInt64), NewInt(math.MaxInt64),
		NewBool(false), NewFloat(math.Copysign(0, -1)), NewFloat(math.NaN()), NewStr("A"), NewStr("a"),
		NewList2(NewInt(1), NewInt(2)), NewEmptyMap().MapSet(NewInt(1), NewInt(2)),
		NewWaif(1, 2), NewSingletonList(NewAnon(9))}
	for _, n := range []int{7, 8, 128, 256} {
		type version struct {
			list Value
			want []Value
		}
		rows := []version{{NewList(make([]Value, n)), make([]Value, n)}}
		for i := range 300 {
			parent := i
			if i%5 == 0 {
				parent = i / 2
			}
			old := rows[parent]
			if i%7 == 0 {
				old.list.Elements()
			}
			at := []int{1, n, n, 2, 1, 0, n + 1}[i%7]
			value := values[i%len(values)]
			expect := slices.Clone(old.want)
			if at >= 1 && at <= n {
				expect[at-1] = value
			}
			got := old.list.Set(at, value)
			if got.Len() != n || got.MayHoldFinalizable() != listElementsMayHoldFinalizable(expect) ||
				got.ByteSize() != uncachedListBytes(NewList(expect)) {
				t.Fatalf("length %d edit %d: wrong size or finalization", n, i)
			}
			rows = append(rows, version{got, expect})
		}
		for i, row := range rows {
			for j, want := range row.want {
				if row.list.Get(j+1) != want {
					t.Fatalf("length %d version %d slot %d changed", n, i, j+1)
				}
			}
			if !slices.Equal(row.list.Elements(), row.want) {
				t.Fatalf("length %d version %d materialized incorrectly", n, i)
			}
		}
	}
}

func TestIndexedListRepeatedBoxedWrite(t *testing.T) {
	for _, n := range []int{10, 100, 1000} {
		rows := make([]Value, n)
		for i := range rows {
			rows[i] = NewList2(NewInt(1), NewInt(2))
		}
		original := NewList(rows)
		first := original.Set(5, original.Get(5).Set(2, NewInt(3)))
		second := first.Set(5, NewStr("a much longer string"))
		if first.n == 0 || second.n == 0 || first.indexedList().base != second.indexedList().base {
			t.Fatalf("%d rows: repeated write copied the backing list", n)
		}
		if first.indexedList().base.get(5).ref != nil {
			t.Fatal("replaced row retained in backing array")
		}
		if original.Get(5).Get(2).Int() != 2 || first.Get(5).Get(2).Int() != 3 {
			t.Fatal("writing a row changed a published version")
		}
		for _, v := range []Value{first, second, second.Set(5, NewObj(8)), second.Set(6, NewStr("other")), second.Set(5, NewInt(4)).Set(6, NewInt(9))} {
			want := NewList(v.Elements())
			if v.ByteSize() != want.ByteSize() || v.Get(5) != want.Get(5) || v.Get(6) != want.Get(6) {
				t.Fatal("materialization changed size or elements")
			}
		}
		if second.Get(5).Str() != "a much longer string" || !second.Set(5, NewWaif(1, 2)).MayHoldFinalizable() {
			t.Fatal("lost replacement or finalization information")
		}
	}
}

func BenchmarkRepeatedListWrite(b *testing.B) {
	for _, n := range []int{2, 7, 8, 10, 16, 32, 64, 96, 127, 128, 129, 192, 255, 256, 257, 512, 2048} {
		base := NewList(make([]Value, n))
		base.ByteSize()
		base.MayHoldFinalizable()
		for _, workload := range []string{"same", "alternate", "sweep", "scatter", "restore", "branch", "materialize"} {
			b.Run(workload+"/"+strconv.Itoa(n), func(b *testing.B) {
				list := base
				var i int
				for b.Loop() {
					i++
					at, value := n, NewInt(int64(i))
					switch workload {
					case "alternate":
						at = 1 + i%2
					case "sweep":
						at = 1 + i%n
					case "scatter":
						at = 1 + (i*37)%n
					case "restore":
						if i%2 == 0 {
							value = NewInt(0)
						}
					case "branch":
						list = base
					}
					list = list.Set(at, value)
					if workload == "materialize" {
						_ = list.Elements()
					}
				}
			})
		}
	}
	for _, n := range []int{10, 100, 1000} {
		b.Run("rows"+strconv.Itoa(n), func(b *testing.B) {
			l := NewEmptyList()
			for range n {
				l = l.Append(NewList2(NewInt(1), NewInt(2)))
			}
			var i int64
			for b.Loop() {
				i++
				l = l.Set(5, l.Get(5).Set(2, NewInt(i)))
				_ = l.ByteSize()
			}
		})
	}
	b.Run("strings", func(b *testing.B) {
		l := NewEmptyList()
		for range 1000 {
			l = l.Append(NewStr("abc"))
		}
		i := 0
		for b.Loop() {
			i++
			l = l.Set(5, NewStr(strconv.Itoa(i)))
			_ = l.ByteSize()
		}
	})
}

func TestIndexedListRetainsLogicalSizeAndBranches(t *testing.T) {
	elements := make([]Value, indexedListMinLength)
	for i := range elements {
		elements[i] = NewInt(int64(i + 1))
	}
	base := NewList(elements)
	first := base.Set(1, NewInt(1000))
	second := first.Set(3, NewInt(2000))
	if first.n == 0 || second.n == 0 || first.indexedList().base != second.indexedList().base {
		t.Fatal("consecutive integer updates copied the backing list")
	}
	if got, want := ListBytesFor([]Value{second, NewInt(1)}, nil), listVarOverhead+base.ByteSize()+valueVarSize; got != want {
		t.Fatalf("argument list size = %d, want %d", got, want)
	}
	if changed := second.Set(3, NewInt(3)); !changed.Equal(first) || changed.Equal(second) {
		t.Fatalf("restoring one replacement changed the wrong list")
	}
	if second.Set(0, NewInt(500)) != second || second.Set(second.Len()+1, NewInt(500)) != second {
		t.Fatal("an out-of-range replacement changed the list")
	}
	if base.Get(1).Int() != 1 || first.Get(3).Int() != 3 || second.Get(1).Int() != 1000 || second.Get(3).Int() != 2000 {
		t.Fatal("a changed element leaked across a list alias")
	}
	withWaif := second.Set(3, NewWaif(1, 2))
	if withWaif.n != 0 || !withWaif.MayHoldFinalizable() || second.MayHoldFinalizable() || second.Get(3).Int() != 2000 {
		t.Fatal("replacing an integer with a WAIF changed the alias or lost finalization metadata")
	}
}

func TestIndexedListConcurrentMaterialization(t *testing.T) {
	base := NewList(make([]Value, indexedListMinLength))
	for _, count := range []int{1, 2, 32} {
		shared := base
		for i := 1; i <= count; i++ {
			shared = shared.Set(i, NewInt(int64(i+10)))
		}
		var workers sync.WaitGroup
		for n := range 16 {
			workers.Go(func() {
				values := shared.Elements()
				for i, value := range values[:count] {
					if value.Int() != int64(i+11) {
						t.Errorf("index %d = %v, want %d", i, value, i+11)
					}
				}
				branch := shared.Set(1, NewInt(int64(n+100)))
				appended := shared.Append(NewInt(int64(n)))
				if appended.Get(base.Len()+1) != NewInt(int64(n)) {
					t.Error("concurrent append lost its suffix")
				}
				if branch.Get(1).Int() != int64(n+100) || shared.Get(1).Int() != 11 {
					t.Error("a concurrent replacement mutated the published list")
				}
			})
		}
		workers.Wait()
		if count > 1 && shared.indexedList().replacements.mapHasToastRoot() {
			t.Fatal("materialization built an ordered map index for unordered replacements")
		}
	}
}
