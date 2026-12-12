package commitgate

import (
	"context"
	"errors"
	"testing"
)

func TestSharedIntoUsesCallerStorage(t *testing.T) {
	var gate Gate
	var storage Grant
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range 2 {
		grant, err := gate.AcquireSharedInto(ctx, &storage)
		if err != nil || grant != &storage || !grant.Owns(&gate, Shared) {
			t.Fatalf("caller grant = %p, want %p with shared ownership (err %v)", grant, &storage, err)
		}
		if !grant.Release() || grant.Release() || gate.activeReaders() != 0 {
			t.Fatal("release must consume shared ownership once")
		}
	}
}

type cancelAfterFirstErrCheck struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelAfterFirstErrCheck) Err() error {
	err := ctx.Context.Err()
	ctx.cancel()
	return err
}

func TestSharedIntoCancelsAcquiredReader(t *testing.T) {
	var gate Gate
	var storage Grant
	ctx, cancel := context.WithCancel(t.Context())
	grant, err := gate.AcquireSharedInto(cancelAfterFirstErrCheck{Context: ctx, cancel: cancel}, &storage)
	if grant != nil || !errors.Is(err, context.Canceled) || gate.activeReaders() != 0 {
		t.Fatalf("grant = %p, err = %v, readers = %d; want canceled with no reader", grant, err, gate.activeReaders())
	}
}

func TestSharedIntoWaitsBehindWriter(t *testing.T) {
	var gate Gate
	var storage Grant
	first, err := gate.AcquireSharedInto(t.Context(), &storage)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	writerReady := make(chan *Grant, 1)
	go func() {
		writer, _ := gate.Acquire(t.Context(), Exclusive)
		writerReady <- writer
	}()
	waitQueued(t, &gate, 1)
	var nextStorage Grant
	readerReady := make(chan *Grant, 1)
	go func() {
		reader, _ := gate.AcquireSharedInto(t.Context(), &nextStorage)
		readerReady <- reader
	}()
	waitQueued(t, &gate, 2)
	first.Release()
	writer := <-writerReady
	defer writer.Release()
	select {
	case <-readerReady:
		t.Fatal("reader overtook writer")
	default:
	}
	writer.Release()
	reader := <-readerReady
	defer reader.Release()
	if reader == &nextStorage || !reader.Owns(&gate, Shared) {
		t.Fatalf("queued shared acquisition must own its grant, got %p, storage %p", reader, &nextStorage)
	}
}

func BenchmarkSharedGrantStorage(b *testing.B) {
	b.Run("allocated", func(b *testing.B) {
		var gate Gate
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			grant, err := gate.Acquire(ctx, Shared)
			if err != nil {
				b.Fatal(err)
			}
			grant.Release()
		}
	})
	b.Run("caller", func(b *testing.B) {
		var gate Gate
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			var storage Grant
			grant, err := gate.AcquireSharedInto(ctx, &storage)
			if err != nil {
				b.Fatal(err)
			}
			grant.Release()
		}
	})
}
