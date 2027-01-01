package types

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// mapAppendPairsCases builds each map twice, so Pairs can run on one copy and
// AppendPairs on another that must keep no lookup tree.
func mapAppendPairsCases() map[string]func() Value {
	mixed := func(n int) [][2]Value {
		pairs := make([][2]Value, 0, n)
		for i := range n {
			var key Value
			switch i % 6 {
			case 0:
				key = NewStr("Key" + strconv.Itoa(n-i))
			case 1:
				key = NewInt(int64(n - i))
			case 2:
				key = NewFloat(float64(i) / 3)
			case 3:
				key = NewObj(ObjID(i))
			case 4:
				key = NewErr(ErrorCode(i % 10))
			default:
				key = NewAnon(ObjID(1000 + i))
			}
			pairs = append(pairs, [2]Value{key, NewInt(int64(i))})
		}
		return pairs
	}
	return map[string]func() Value{
		"empty":   func() Value { return NewMap(nil) },
		"flat":    func() Value { return NewMap(mixed(12)) },
		"bulk":    func() Value { return NewMap(mixed(200)) },
		"indexed": func() Value { return NewMap(mixed(40)).MapSet(NewStr("added"), NewInt(1)) },
		"indexed-from-flat": func() Value {
			m := NewMap(nil)
			for i := range 30 {
				m = m.MapSet(NewStr("k"+strconv.Itoa(30-i)), NewInt(int64(i)))
			}
			return m.MapDelete(NewStr("k7"))
		},
		"case-folded-strings": func() Value {
			return NewMap([][2]Value{{NewStr("b"), NewInt(1)}, {NewStr("A"), NewInt(2)}, {NewStr("c"), NewInt(3)}, {NewStr("~"), NewInt(4)}, {NewStr("_"), NewInt(5)}})
		},
		"nan-flat": func() Value {
			return NewMap([][2]Value{{NewFloat(2), NewInt(1)}, {NewFloat(math.NaN()), NewInt(2)}, {NewFloat(1), NewInt(3)}, {NewStr("s"), NewInt(4)}})
		},
		"nan-bulk": func() Value {
			pairs := mixed(100)
			pairs = append(pairs, [2]Value{NewFloat(math.NaN()), NewInt(-1)})
			return NewMap(pairs)
		},
		// The tree order does not separate two lists, so the tree keeps only
		// one of these keys; AppendPairs must reproduce that.
		"dropped-flat": func() Value {
			return NewMap([][2]Value{{NewSingletonList(NewInt(2)), NewInt(1)}, {NewSingletonList(NewInt(1)), NewInt(3)}, {NewStr("s"), NewInt(4)}})
		},
		"dropped-bulk": func() Value {
			pairs := mixed(100)
			pairs = append(pairs, [2]Value{NewSingletonList(NewInt(2)), NewInt(1)}, [2]Value{NewSingletonList(NewInt(1)), NewInt(3)})
			return NewMap(pairs)
		},
		"nan-only-float": func() Value {
			return NewMap([][2]Value{{NewStr("a"), NewInt(1)}, {NewFloat(math.NaN()), NewInt(2)}, {NewInt(3), NewInt(3)}})
		},
	}
}

func TestAppendPairsMatchesPairsWithoutCachingTree(t *testing.T) {
	for name, build := range mapAppendPairsCases() {
		t.Run(name, func(t *testing.T) {
			want := build().Pairs()
			subject := build()
			prefix := [][2]Value{{NewStr("prefix"), NewInt(0)}}
			got := subject.AppendPairs(prefix)
			if subject.mapHasToastRoot() {
				t.Fatal("AppendPairs cached a lookup tree on the map")
			}
			if !got[0][0].Equal(prefix[0][0]) {
				t.Fatal("AppendPairs changed dst's existing elements")
			}
			got = got[1:]
			if dropped := strings.HasPrefix(name, "dropped-"); dropped != (len(want) < subject.Len()) {
				t.Fatalf("Pairs has %d of %d entries", len(want), subject.Len())
			}
			if len(got) != len(want) {
				t.Fatalf("got %d pairs, want %d", len(got), len(want))
			}
			for i := range want {
				if got[i][0].String() != want[i][0].String() || got[i][1].String() != want[i][1].String() {
					t.Fatalf("pair %d = %v, want %v", i, got[i], want[i])
				}
			}
		})
	}
}

func TestCollectAnonymousRefsReadsMapsWithoutCachingTree(t *testing.T) {
	inner := NewMap([][2]Value{{NewStr("x"), NewAnon(7)}})
	pairs := [][2]Value{{NewAnon(5), NewInt(1)}, {NewStr("nested"), inner}}
	for i := range 40 {
		pairs = append(pairs, [2]Value{NewInt(int64(i)), NewStr("plain")})
	}
	for name, m := range map[string]Value{
		"flat":    NewMap(pairs[:2]),
		"bulk":    NewMap(pairs),
		"indexed": NewMap(pairs).MapSet(NewAnon(9), NewAnon(11)),
	} {
		t.Run(name, func(t *testing.T) {
			out := make(map[ObjID]struct{})
			CollectAnonymousRefs(NewList([]Value{NewInt(1), m}), out, false)
			for _, id := range []ObjID{5, 7} {
				if _, ok := out[id]; !ok {
					t.Fatalf("missing anonymous ref %d in %v", id, out)
				}
			}
			if name == "indexed" {
				for _, id := range []ObjID{9, 11} {
					if _, ok := out[id]; !ok {
						t.Fatalf("missing anonymous ref %d in %v", id, out)
					}
				}
			}
			if m.mapHasToastRoot() || inner.mapHasToastRoot() {
				t.Fatal("CollectAnonymousRefs cached a lookup tree on a map")
			}
		})
	}
	plain := NewMap([][2]Value{{NewStr("a"), NewInt(1)}})
	out := make(map[ObjID]struct{})
	CollectAnonymousRefs(plain, out, false)
	if len(out) != 0 || plain.mapHasToastRoot() {
		t.Fatalf("plain map: refs %v, tree cached %v", out, plain.mapHasToastRoot())
	}
}

func TestCollectAnonymousRefsIgnoresUnwrittenMapPairs(t *testing.T) {
	value := NewMap([][2]Value{
		{NewSingletonList(NewInt(1)), NewAnon(5)},
		{NewSingletonList(NewInt(2)), NewAnon(7)},
	})
	pairs := value.AppendPairs(nil)
	if len(pairs) != 1 || pairs[0][1].ID() != 5 {
		t.Fatalf("checkpoint pairs = %v, want one pair referencing anonymous object 5", pairs)
	}
	refs := make(map[ObjID]struct{})
	CollectAnonymousRefs(value, refs, false)
	if _, ok := refs[5]; !ok || len(refs) != 1 {
		t.Fatalf("checkpoint refs = %v, want only anonymous object 5", refs)
	}
	if value.mapHasToastRoot() {
		t.Fatal("CollectAnonymousRefs cached a lookup tree on the map")
	}
}
