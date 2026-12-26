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

// An owner whose remembered WAIF is gone still holds its number while another
// of its WAIFs lives, and gives it up after the last one.
func TestWaifOwnerReservationOutlivesItsRememberedWaif(t *testing.T) {
	const owner types.ObjID = 42
	s := NewStore()
	collect := func(waif types.WeakWaif) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			runtime.GC()
			if _, alive := waif.Value(); !alive {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("unreachable WAIF was not collected")
	}
	register := func() (types.Value, types.WeakWaif) {
		w := types.NewWaif(57, owner)
		s.RegisterWaif(57, w)
		return w, w.WeakWaif()
	}
	first, firstWeak := register()
	second, secondWeak := register()
	runtime.KeepAlive(first)
	first = types.None
	collect(firstWeak)
	if !s.waifSlotReserved(owner) {
		t.Fatal("number was free while its owner still had a live WAIF")
	}
	if remembered := s.waifRegistryFor(57).owners[owner]; remembered != secondWeak {
		t.Fatal("the live WAIF was not remembered")
	}
	runtime.KeepAlive(second)
	second = types.None
	collect(secondWeak)
	if s.waifSlotReserved(owner) {
		t.Fatal("number stayed reserved after its owner's last WAIF")
	}
	if _, known := s.waifRegistryFor(57).owners[owner]; known {
		t.Fatal("an owner without WAIFs was not forgotten")
	}
}

// A number whose recycled owner still has a WAIF among many others.
func BenchmarkWaifOwnerSlotReserved(b *testing.B) {
	const owner types.ObjID = 1000
	s := NewStore()
	waifs := make([]types.Value, 32768)
	for i := range waifs {
		waifs[i] = types.NewWaif(types.ObjID(i%32), types.ObjID(i%256))
		s.RegisterWaif(waifs[i].Class(), waifs[i])
	}
	w := types.NewWaif(1, owner)
	s.RegisterWaif(1, w)
	for b.Loop() {
		if !s.waifSlotReserved(owner) {
			b.Fatal("owner's number was free")
		}
	}
	runtime.KeepAlive(waifs)
	runtime.KeepAlive(w)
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
