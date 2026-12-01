package store

import (
	"testing"
	"time"
)

func TestStoreGetUsesObjectShardAndRespectsWriters(t *testing.T) {
	s := NewStore()
	_, ec := s.DirectTxn().CreateObject(nil, 0, true)
	requireNone(t, "create shard zero fixture", ec)
	id, ec := s.DirectTxn().CreateObject(nil, 0, true)
	requireNone(t, "create independent fixture", ec)

	startGet := func() (<-chan struct{}, <-chan bool) {
		started, done := make(chan struct{}), make(chan bool, 1)
		go func() {
			close(started)
			view, ok := s.Get(id)
			done <- ok && view.Anonymous
		}()
		return started, done
	}

	shardZero := &s.mu.shards[0].mu
	shardZero.Lock()
	_, done := startGet()
	select {
	case ok := <-done:
		shardZero.Unlock()
		if !ok {
			t.Fatal("Get did not find the anonymous object")
		}
	case <-time.After(time.Second):
		shardZero.Unlock()
		<-done
		t.Fatal("Get of an independent identity waited for shard zero")
	}

	s.mu.Lock()
	started, done := startGet()
	<-started
	select {
	case <-done:
		s.mu.Unlock()
		t.Fatal("Get completed while the object store writer held the lock")
	case <-time.After(20 * time.Millisecond):
		s.mu.Unlock()
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("Get did not find the object after the writer released")
		}
	case <-time.After(time.Second):
		t.Fatal("Get did not complete after the writer released")
	}
}
