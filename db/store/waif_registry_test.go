package store

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/MongooseMoo/barn/types"
)

func TestWaifRegistryDoesNotKeepWaifsAlive(t *testing.T) {
	s := NewStore()
	func() {
		waif := types.NewWaif(57, 0)
		s.RegisterWaif(57, waif)
		s.RegisterWaif(57, waif)
		if got := s.WaifCount(); got != 1 {
			t.Fatalf("WaifCount() while reachable = %d, want 1", got)
		}
		runtime.KeepAlive(waif)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for s.WaifCount() != 0 && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	if got := s.WaifCount(); got != 0 {
		t.Fatalf("WaifCount() after collection = %d, want 0", got)
	}
	if got := s.WaifCountByClass(); len(got) != 0 {
		t.Fatalf("WaifCountByClass() after collection = %#v, want empty", got)
	}
}

func TestWaifRegistryDoesNotKeepStoreAlive(t *testing.T) {
	const classID = 57
	waif := types.NewWaif(classID, 0)
	store := func() weak.Pointer[Store] {
		s := NewStore()
		s.RegisterWaif(classID, waif)
		return weak.Make(s)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if store.Value() == nil {
			runtime.KeepAlive(waif)
			return
		}
		time.Sleep(time.Millisecond)
	}
	runtime.KeepAlive(waif)
	t.Fatal("reachable WAIF retained its unreachable registry")
}

func TestWaifRegistrationPrunesCollectedClassesInItsShard(t *testing.T) {
	const oldClass types.ObjID = 57
	s := NewStore()
	var last types.WeakWaif
	for range minWaifRegistrySweep {
		value := types.NewWaif(oldClass, 0)
		last = value.WeakWaif()
		s.RegisterWaif(oldClass, value)
	}
	runtime.GC()
	if _, alive := last.Value(); alive {
		t.Fatal("fixture retained reclaimed WAIFs")
	}
	otherClass := oldClass + waifRegistryShardCount
	replacement := types.NewWaif(otherClass, 42)
	s.RegisterWaif(otherClass, replacement)
	if _, exists := s.waifRegistryFor(oldClass).classes[oldClass]; exists {
		t.Fatal("insertion did not prune the collected class in its shard")
	}
	if got := s.WaifCountByOwner(42); got != 1 {
		t.Fatalf("live replacement count = %d, want 1", got)
	}
	runtime.KeepAlive(replacement)
}

func BenchmarkWaifCreation(b *testing.B) {
	b.Run("detached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			waif := types.NewWaif(57, 0)
			runtime.KeepAlive(waif)
		}
	})
	b.Run("registered", func(b *testing.B) {
		store := NewStore()
		b.ReportAllocs()
		for b.Loop() {
			waif := types.NewWaif(57, 0)
			store.RegisterWaif(57, waif)
		}
	})
}
