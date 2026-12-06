package types

import (
	"testing"
	"time"
)

func TestWaifImageAttachedReaderSharesLock(t *testing.T) {
	w, clock := NewWaif(1, 1), new(WaifDomain)
	initial, ok := w.WaifImageAt(clock, 0)
	if !ok {
		t.Fatal("initial attachment failed")
	}
	result := make(chan *WaifImage, 1)
	rep := w.waifRep()
	rep.mu.RLock()
	defer rep.mu.RUnlock()
	go func() {
		image, _ := w.WaifImageAt(clock, 0)
		result <- image
	}()
	select {
	case image := <-result:
		if image != initial {
			t.Fatal("reader selected a different image")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("attached reader blocked behind another reader")
	}
}

func TestWaifImageConcurrentColdAttachment(t *testing.T) {
	w := NewWaif(1, 1).SetProperty("p", NewInt(7))
	clockA, clockB := new(WaifDomain), new(WaifDomain)
	type read struct {
		clock *WaifDomain
		image *WaifImage
	}
	start := make(chan struct{})
	reads := make(chan read, 16)
	for i := range cap(reads) {
		clock := clockA
		if i%2 != 0 {
			clock = clockB
		}
		go func() {
			<-start
			image, _ := w.WaifImageAt(clock, 0)
			reads <- read{clock, image}
		}()
	}
	close(start)
	var first read
	successes := 0
	for range cap(reads) {
		next := <-reads
		if next.image == nil {
			continue
		}
		if first.image == nil {
			first = next
		} else if next != first {
			t.Fatal("cold readers attached to different clocks or images")
		}
		p, ok := next.image.Property("p")
		if !ok || p.Int() != 7 {
			t.Fatal("reader missed detached constructor state")
		}
		successes++
	}
	if successes != 8 {
		t.Fatalf("successful readers = %d, want 8", successes)
	}
}

func BenchmarkWaifImageReaderLock(b *testing.B) {
	for _, mode := range []string{"serial", "parallel"} {
		b.Run(mode, func(b *testing.B) {
			w, clock := NewWaif(1, 1), new(WaifDomain)
			w.WaifImageAt(clock, 0)
			b.ReportAllocs()
			if mode == "serial" {
				for b.Loop() {
					w.WaifImageAt(clock, 0)
				}
				return
			}
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					w.WaifImageAt(clock, 0)
				}
			})
		})
	}
}
