package types

import (
	"strconv"
	"sync"
	"testing"
)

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
	for _, count := range []int{2, 32} {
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
				if branch.Get(1).Int() != int64(n+100) || shared.Get(1).Int() != 11 {
					t.Error("a concurrent replacement mutated the published list")
				}
			})
		}
		workers.Wait()
		if shared.indexedList().replacements.mapHasToastRoot() {
			t.Fatal("materialization built an ordered map index for unordered replacements")
		}
	}
}
