package store

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

// queueLines queues what n notifications do to a list that keeps its last keep
// lines, as the task that sees before runs them.
func queueLines(st *mapKeyState, before types.Value, n, keep, limit int, fold bool) types.Value {
	add := func(op projection) {
		if fold {
			st.queue(op)
		} else {
			st.ops = append(st.ops, op)
		}
	}
	k := types.NewInt(int64(keep))
	for i := range n {
		line := types.NewInt(int64(1000 + i))
		before = before.Append(line)
		add(projection{plan: &slotop.Plan{Kind: slotop.Append}, value: types.NewList([]types.Value{line}), limit: limit})
		over := before.Len() > keep
		add(projection{plan: &slotop.Plan{Kind: slotop.Length, Compare: slotop.GT}, arg: k, present: over})
		if over {
			before = before.Slice(before.Len()-keep+1, before.Len())
			add(projection{plan: &slotop.Plan{Kind: slotop.Trim}, arg: k, limit: limit})
		}
	}
	return before
}

func ints(n int) types.Value {
	elements := make([]types.Value, n)
	for i := range elements {
		elements[i] = types.NewInt(int64(i))
	}
	return types.NewList(elements)
}

// A folded replay gives what the full one gives on every length of list, for
// tasks that began on every length.
func TestFoldedReplayMatchesTheFullOne(t *testing.T) {
	for keep := range 7 {
		for start := range 9 {
			for lines := range 12 {
				var full, folded mapKeyState
				queueLines(&full, ints(start), lines, keep, 0, false)
				queueLines(&folded, ints(start), lines, keep, 0, true)
				if len(folded.ops) > 9 {
					t.Fatalf("keep %d start %d lines %d: %d steps", keep, start, lines, len(folded.ops))
				}
				for live := range 12 {
					want, ok := full.replay(ints(live), nil)
					got, gotOK := folded.replay(ints(live), nil)
					if ok != gotOK || ok && !want.Identical(got) {
						t.Fatalf("keep %d start %d lines %d live %d: full %v %v, folded %v %v", keep, start, lines, live, want, ok, got, gotOK)
					}
				}
			}
		}
	}
}

// Near the size limit a folded replay may refuse more, never less.
func TestFoldedReplayKeepsTheSizeLimit(t *testing.T) {
	for limit := types.ValueBytes(ints(1)); limit <= types.ValueBytes(ints(20)); limit += 8 {
		for start := range 9 {
			for lines := range 8 {
				var full, folded mapKeyState
				queueLines(&full, ints(start), lines, 5, limit, false)
				queueLines(&folded, ints(start), lines, 5, limit, true)
				for live := range 12 {
					want, ok := full.replay(ints(live), nil)
					if got, gotOK := folded.replay(ints(live), nil); gotOK && (!ok || !want.Identical(got)) {
						t.Fatalf("limit %d start %d lines %d live %d: folded replay accepted what the full one refuses", limit, start, lines, live)
					}
				}
			}
		}
	}
}

func BenchmarkReplayLines(b *testing.B) {
	line := types.NewStr(strings.Repeat("x", 80))
	elements := make([]types.Value, 500)
	for i := range elements {
		elements[i] = line
	}
	live := types.NewList(elements)
	for _, c := range []struct {
		name string
		fold bool
	}{{"full", false}, {"folded", true}} {
		b.Run(c.name, func(b *testing.B) {
			var st mapKeyState
			queueLines(&st, live, 21, 500, 1<<26, c.fold)
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := st.replay(live, nil); !ok {
					b.Fatal("replay refused")
				}
			}
		})
	}
	b.Run("queue", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var st mapKeyState
			queueLines(&st, live, 21, 500, 1<<26, true)
		}
	})
	b.Run("queue-full", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var st mapKeyState
			queueLines(&st, live, 21, 500, 1<<26, false)
		}
	})
}
