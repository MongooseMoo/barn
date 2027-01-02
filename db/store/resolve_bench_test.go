package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// benchChainStore builds a `depth`-deep single-inheritance chain with the target
// verb and property defined only on the root, so every resolution from the leaf
// walks the whole chain — the shape of real MOO dispatch, where $string_utils
// and friends sit several hops above the object being called.
func benchChainStore(b *testing.B, depth int, verbsPerObject int) *Store {
	b.Helper()
	s := NewStore()
	for id := types.ObjID(0); id < types.ObjID(depth); id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatalf("Add #%d: %v", id, err)
		}
		if id > 0 {
			if ec := s.ChangeParents(id, []types.ObjID{id - 1}); ec != types.E_NONE {
				b.Fatalf("ChangeParents #%d: %v", id, ec)
			}
		}
		for v := 0; v < verbsPerObject; v++ {
			name := "filler" + string(rune('a'+v)) + string(rune('0'+int(id)%10))
			verb := NewVerb([]string{name}, 0, VerbRead|VerbExecute,
				VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 0;"})
			if _, ec := s.AddVerb(id, verb); ec != types.E_NONE {
				b.Fatalf("AddVerb #%d %q: %v", id, name, ec)
			}
		}
	}
	target := NewVerb([]string{"target"}, 0, VerbRead|VerbExecute,
		VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})
	if _, ec := s.AddVerb(0, target); ec != types.E_NONE {
		b.Fatalf("AddVerb target: %v", ec)
	}
	if ec := s.DirectTxn().DefineProperty(0, "targetprop", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
		b.Fatalf("DefineProperty: %v", ec)
	}
	return s
}

func BenchmarkTxnFindVerbAncestry(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tx.findVerb(leaf, "target", true); err != nil {
			b.Fatalf("findVerb: %v", err)
		}
	}
}

// BenchmarkTxnHasAncestor is isa() and occupants() from a leaf: once to the
// root (a hit after the whole chain) and once to an unrelated object (a miss).
func BenchmarkTxnHasAncestor(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 0)
	if err := s.Add(NewObject(depth, 0)); err != nil {
		b.Fatalf("Add unrelated: %v", err)
	}
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !tx.HasAncestor(leaf, 0) || tx.HasAncestor(leaf, depth) {
			b.Fatal("HasAncestor gave the wrong answer")
		}
	}
}

// BenchmarkTxnFindParentVerb is pass() from the leaf's verb: the walk starts at
// the leaf's parent and has no memo.
func BenchmarkTxnFindParentVerb(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tx.FindParentVerb(leaf, "target"); err != nil {
			b.Fatalf("FindParentVerb: %v", err)
		}
	}
}

func BenchmarkTxnFindVerbMissing(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx.findVerb(leaf, "absent", true)
	}
}

// The *MemoHit variants resolve in a transaction that did not do the walk
// itself: an earlier transaction published it to the store-level dispatch
// memo, which is how a task meets nearly every verb it calls.
func benchMemoHitTxn(b *testing.B, name string) (*StoreTxn, types.ObjID) {
	b.Helper()
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	warm := s.BeginSnapshot(0)
	warm.findVerb(leaf, name, true)
	warm.Release()
	tx := s.BeginSnapshot(0)
	b.Cleanup(tx.Release)
	return tx, leaf
}

func BenchmarkTxnFindVerbMemoHit(b *testing.B) {
	tx, leaf := benchMemoHitTxn(b, "target")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tx.findVerb(leaf, "target", true); err != nil {
			b.Fatalf("findVerb: %v", err)
		}
	}
}

// A fresh transaction resolves many different receivers through the shared memo.
func BenchmarkTxnPopulateVerbMemo(b *testing.B) {
	const receivers = 64
	s := benchChainStore(b, receivers, 0)
	warm := s.BeginSnapshot(0)
	for id := range types.ObjID(receivers) {
		if _, _, err := warm.findVerb(id, "target", true); err != nil {
			b.Fatal(err)
		}
	}
	warm.Release()
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		for id := range types.ObjID(receivers) {
			if _, _, err := tx.findVerb(id, "target", true); err != nil {
				b.Fatal(err)
			}
		}
		tx.Release()
	}
}

func BenchmarkTxnPopulateVerbMemoWritingSlices(b *testing.B) {
	const receivers = 64
	s := benchChainStore(b, receivers+1, 0)
	var previous *StoreTxn
	names := [2]string{"before", "after"}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		tx := s.BeginSnapshotAfter(previous)
		previous.ReturnSliceSnapshot()
		for id := range types.ObjID(receivers) {
			if _, _, err := tx.findVerb(id, "target", true); err != nil {
				b.Fatal(err)
			}
		}
		if ec := tx.SetObjectName(receivers, names[i%len(names)]); ec != types.E_NONE {
			b.Fatal(ec)
		}
		if ec := tx.Commit(); ec != types.E_NONE {
			b.Fatal(ec)
		}
		tx.Release()
		previous = tx
	}
	previous.ReturnSliceSnapshot()
}

func BenchmarkTxnFindVerbMemoHitWriting(b *testing.B) {
	tx, leaf := benchMemoHitTxn(b, "target")
	tx.mutableObject(leaf)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tx.findVerb(leaf, "target", true); err != nil {
			b.Fatalf("findVerb: %v", err)
		}
	}
}

func BenchmarkTxnFindVerbMemoHitMissing(b *testing.B) {
	tx, leaf := benchMemoHitTxn(b, "absent")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx.findVerb(leaf, "absent", true)
	}
}

// The *NoMemo variants privatize an object first, which is what every writing
// task does and what permanently disables the resolution memo. They therefore
// measure the reusable-scratch change on its own, with no memoization at all —
// the pessimistic case, and directly comparable to the same benchmark run
// against master.
func BenchmarkTxnFindVerbAncestryNoMemo(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.mutableObject(leaf)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := tx.findVerb(leaf, "target", true); err != nil {
			b.Fatalf("findVerb: %v", err)
		}
	}
}

func BenchmarkTxnFindPropertyAncestryNoMemo(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.mutableObject(leaf)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ec := tx.findProperty(leaf, "targetprop"); ec != types.E_NONE {
			b.Fatalf("findProperty: %v", ec)
		}
	}
}

func BenchmarkTxnFindPropertyAncestry(b *testing.B) {
	const depth = 6
	s := benchChainStore(b, depth, 8)
	leaf := types.ObjID(depth - 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ec := tx.findProperty(leaf, "targetprop"); ec != types.E_NONE {
			b.Fatalf("findProperty: %v", ec)
		}
	}
}

// The property *MemoHit variants resolve an inherited property from the leaf of
// a depth-6 chain after an earlier transaction published the walk to the
// store-level property memo.
func benchPropMemoHitTxn(b *testing.B, name string) (*StoreTxn, types.ObjID) {
	b.Helper()
	const depth = 6
	s := benchChainStore(b, depth, 8)
	if err := s.Add(NewObject(depth, 0)); err != nil {
		b.Fatalf("Add unrelated: %v", err)
	}
	leaf := types.ObjID(depth - 1)
	warm := s.BeginSnapshot(0)
	warm.findProperty(leaf, name)
	warm.Release()
	tx := s.BeginSnapshot(0)
	b.Cleanup(tx.Release)
	return tx, leaf
}

func BenchmarkTxnFindPropertyMemoHit(b *testing.B) {
	tx, leaf := benchPropMemoHitTxn(b, "targetprop")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ec := tx.findProperty(leaf, "targetprop"); ec != types.E_NONE {
			b.Fatalf("findProperty: %v", ec)
		}
	}
}

// BenchmarkTxnFindPropertyMemoHitWriting reads the same property after the
// transaction has privatized an object off the chain: a task that has staged
// one write and keeps reading objects it never wrote.
func BenchmarkTxnFindPropertyMemoHitWriting(b *testing.B) {
	tx, leaf := benchPropMemoHitTxn(b, "targetprop")
	tx.mutableObject(leaf + 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ec := tx.findProperty(leaf, "targetprop"); ec != types.E_NONE {
			b.Fatalf("findProperty: %v", ec)
		}
	}
}

func BenchmarkTxnFindPropertyMemoHitWritingMissing(b *testing.B) {
	tx, leaf := benchPropMemoHitTxn(b, "absent")
	tx.mutableObject(leaf + 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ec := tx.findProperty(leaf, "absent"); ec != types.E_PROPNF {
			b.Fatalf("findProperty: %v", ec)
		}
	}
}

// BenchmarkTxnPopulatePropertyMemoWriting is a fresh writing transaction
// reading one property once on each of many receivers below a depth-6 chain,
// every one a shared memo hit: the first-read cost of a writer.
func BenchmarkTxnPopulatePropertyMemoWriting(b *testing.B) {
	const depth, receivers = 6, 64
	s := benchChainStore(b, depth, 0)
	first := types.ObjID(depth)
	for id := first; id < first+receivers; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatalf("Add #%d: %v", id, err)
		}
		if ec := s.ChangeParents(id, []types.ObjID{depth - 1}); ec != types.E_NONE {
			b.Fatalf("ChangeParents #%d: %v", id, ec)
		}
	}
	unrelated := first + receivers
	if err := s.Add(NewObject(unrelated, 0)); err != nil {
		b.Fatalf("Add unrelated: %v", err)
	}
	warm := s.BeginSnapshot(0)
	for id := first; id < first+receivers; id++ {
		if _, _, ec := warm.findProperty(id, "targetprop"); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	warm.Release()
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		tx.mutableObject(unrelated)
		for id := first; id < first+receivers; id++ {
			if _, _, ec := tx.findProperty(id, "targetprop"); ec != types.E_NONE {
				b.Fatal(ec)
			}
		}
		tx.Release()
	}
}

// BenchmarkTxnInterleavedPropertyMemoWriting is a writing transaction that
// alternates between privatizing an object off the chain and reading a
// property twice on each of many receivers below a depth-6 chain, every first
// read a shared memo hit: a task that writes as it goes.
func BenchmarkTxnInterleavedPropertyMemoWriting(b *testing.B) {
	const depth, receivers, rounds = 6, 16, 8
	s := benchChainStore(b, depth, 0)
	first := types.ObjID(depth)
	for id := first; id < first+receivers; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatalf("Add #%d: %v", id, err)
		}
		if ec := s.ChangeParents(id, []types.ObjID{depth - 1}); ec != types.E_NONE {
			b.Fatalf("ChangeParents #%d: %v", id, ec)
		}
	}
	unrelated := first + receivers
	for id := unrelated; id < unrelated+rounds; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			b.Fatalf("Add unrelated #%d: %v", id, err)
		}
	}
	warm := s.BeginSnapshot(0)
	for id := first; id < first+receivers; id++ {
		if _, _, ec := warm.findProperty(id, "targetprop"); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	warm.Release()
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		for r := types.ObjID(0); r < rounds; r++ {
			tx.mutableObject(unrelated + r)
			for range 2 {
				for id := first; id < first+receivers; id++ {
					if _, _, ec := tx.findProperty(id, "targetprop"); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
			}
		}
		tx.Release()
	}
}

// BenchmarkTxnReadLoadedProperty resolves inherited properties of objects whose
// slots share a base, as every loaded object's do, in a fresh transaction per
// iteration. Each key is a shared memo hit; reads says how often one is read.
func BenchmarkTxnReadLoadedProperty(b *testing.B) {
	const depth, receivers = 6, 24
	names := []string{"one", "two", "three", "four"}
	s := benchChainStore(b, depth+receivers+1, 0)
	for id := types.ObjID(depth); id < depth+receivers; id++ {
		if ec := s.ChangeParents(id, []types.ObjID{depth - 1}); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	for _, name := range names {
		if ec := s.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	s.ShareLoadedPropertySlots(nil)
	read := func(tx *StoreTxn, times int) {
		for range times {
			for id := types.ObjID(depth); id < depth+receivers; id++ {
				for _, name := range names {
					if _, _, ec := tx.findProperty(id, name); ec != types.E_NONE {
						b.Fatal(ec)
					}
				}
			}
		}
	}
	warm := s.BeginSnapshot(0)
	read(warm, 1)
	warm.Release()
	for _, writing := range []bool{false, true} {
		for _, reads := range []int{1, 2, 4} {
			b.Run(fmt.Sprintf("writing=%t/reads=%d", writing, reads), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tx := s.BeginSliceSnapshot(false)
					if writing {
						tx.mutableObject(depth + receivers)
					}
					read(tx, reads)
					tx.ReturnSliceSnapshot()
				}
			})
		}
	}
}

// BenchmarkTxnFindLivePropertyRepeated is a VM read of a property the
// transaction has already resolved, over enough receivers to leave the CPU's
// nearest cache.
func BenchmarkTxnFindLivePropertyRepeated(b *testing.B) {
	const depth, receivers = 6, 128
	s := benchChainStore(b, depth+receivers+1, 0)
	for id := types.ObjID(depth); id < depth+receivers; id++ {
		if ec := s.ChangeParents(id, []types.ObjID{depth - 1}); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	s.MarkHotProperty(depth+receivers, "unrelated")
	s.ShareLoadedPropertySlots(nil)
	for _, writing := range []bool{false, true} {
		b.Run(fmt.Sprintf("writing=%t", writing), func(b *testing.B) {
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if writing {
				tx.mutableObject(depth + receivers)
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				var ec types.ErrorCode
				if _, ec, tx = tx.FindLivePropertyRenewing(types.ObjID(depth+i%receivers), "targetprop"); ec != types.E_NONE {
					b.Fatal(ec)
				}
			}
		})
	}
}

// BenchmarkTxnClearState asks is_clear_property's question of 64 properties
// inherited from one chain, once or four times each per transaction.
func BenchmarkTxnClearState(b *testing.B) {
	for _, depth := range []int{6, 60, 120} {
		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			benchmarkClearReceivers(b, depth)
		})
	}
}

func benchmarkClearReceivers(b *testing.B, depth int) {
	const receivers = 64
	s := benchChainStore(b, depth+receivers+1, 0)
	for id := types.ObjID(depth); id < types.ObjID(depth+receivers); id++ {
		if ec := s.ChangeParents(id, []types.ObjID{types.ObjID(depth - 1)}); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	s.ShareLoadedPropertySlots(nil)
	for _, reads := range []int{1, 4} {
		b.Run(fmt.Sprintf("reads=%d", reads), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tx := s.BeginSnapshot(0)
				tx.mutableObject(types.ObjID(depth + receivers))
				for range reads {
					for id := types.ObjID(depth); id < types.ObjID(depth+receivers); id++ {
						if _, clear, ec := tx.FindLivePropertyWithClearState(id, "targetprop"); ec != types.E_NONE || !clear {
							b.Fatal(clear, ec)
						}
					}
				}
				tx.Release()
			}
		})
	}
}

// BenchmarkMetadataDepth covers the chain built inside the reading task in
// issue 2744 and the same chain as seen by a subsequent task.
func BenchmarkMetadataDepth(b *testing.B) {
	for _, depth := range []int{0, 1, 8, 9, 60, 120} {
		for _, staged := range []bool{true, false} {
			b.Run(fmt.Sprintf("depth=%d/staged=%t", depth, staged), func(b *testing.B) {
				s := NewStore()
				tx := s.BeginSnapshot(0)
				id := metadataChain(b, tx, depth)
				if !staged {
					if ec := tx.Commit(); ec != types.E_NONE {
						b.Fatal(ec)
					}
					tx.Release()
					tx = s.BeginSnapshot(0)
				}
				defer tx.Release()
				b.ReportAllocs()
				for b.Loop() {
					if _, clear, ec := tx.FindLivePropertyWithClearState(id, "p"); ec != types.E_NONE || clear != (depth != 0) {
						b.Fatal(clear, ec)
					}
				}
			})
		}
	}
}

// BenchmarkTxnReadManyProperties reads more distinct properties than one small
// table holds, then reads them all again, as a task that walks the world does.
func BenchmarkTxnReadManyProperties(b *testing.B) {
	const depth = 6
	for _, receivers := range []int{8, 2000} {
		b.Run(fmt.Sprintf("receivers=%d", receivers), func(b *testing.B) {
			s := benchChainStore(b, depth+receivers+1, 0)
			end := types.ObjID(depth + receivers)
			for id := types.ObjID(depth); id < end; id++ {
				if ec := s.ChangeParents(id, []types.ObjID{depth - 1}); ec != types.E_NONE {
					b.Fatal(ec)
				}
			}
			s.ShareLoadedPropertySlots(nil)
			b.ReportAllocs()
			for b.Loop() {
				tx := s.BeginSnapshot(0)
				tx.mutableObject(end)
				for range 4 {
					for id := types.ObjID(depth); id < end; id++ {
						if _, ec := tx.FindLiveProperty(id, "targetprop"); ec != types.E_NONE {
							b.Fatal(ec)
						}
					}
				}
				tx.Release()
			}
		})
	}
}
