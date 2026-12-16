package store

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestNumberedHistoryExpiresWithoutRewritingObject(t *testing.T) {
	s := NewStore()
	originalNames := []string{"first original", "second original", "third original"}
	for index, name := range originalNames {
		id := types.ObjID(index)
		object := NewObjectBuilder(id)
		object.SetName(name)
		if err := s.Add(object.Build()); err != nil {
			t.Fatal(err)
		}
	}
	first := s.BeginSnapshot(0)
	defer first.Release()
	writer := s.DirectTxn()
	if err := writer.SetObjectName(2, "first publication"); err != types.E_NONE {
		t.Fatal(err)
	}
	if err := writer.SetObjectName(0, "new name"); err != types.E_NONE {
		t.Fatal(err)
	}
	second := s.BeginSnapshot(0)
	defer second.Release()
	if err := writer.SetObjectName(1, "another new name"); err != types.E_NONE {
		t.Fatal(err)
	}
	third := s.BeginSnapshot(0)
	defer third.Release()
	if err := writer.SetObjectName(2, "second publication"); err != types.E_NONE {
		t.Fatal(err)
	}
	if name, err := first.ObjectName(0); err != types.E_NONE || name != originalNames[0] {
		t.Fatalf("first snapshot saw %q (%v), want %q", name, err, originalNames[0])
	}
	first.Release()
	if got := s.historyLen(0); got != 0 {
		t.Fatalf("cold object #0 retains %d images after its last old reader released", got)
	}
	if got := s.historyLen(1); got != 1 {
		t.Fatalf("object #1 retains %d images while needed by the second reader, want 1", got)
	}
	if name, err := second.ObjectName(1); err != types.E_NONE || name != originalNames[1] {
		t.Fatalf("second snapshot saw %q (%v), want %q", name, err, originalNames[1])
	}
	second.Release()
	if got := s.historyLen(1); got != 0 {
		t.Fatalf("cold object #1 retains %d images after its last old reader released", got)
	}
	if name, err := third.ObjectName(2); err != types.E_NONE || name != "first publication" {
		t.Fatalf("third snapshot saw %q (%v), want first publication", name, err)
	}
	third.Release()
	if got := s.HistoryStats().Entries; got != 0 {
		t.Fatalf("retained %d images after the final release", got)
	}
}

func TestNumberedHistoryExpiresAfterRecycleAndRenumber(t *testing.T) {
	s := makeRenumberRoles(t, 1)
	before := s.BeginSnapshot(0)
	defer before.Release()
	if err := s.Renumber(1, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Recycle(3); err != nil {
		t.Fatal(err)
	}
	if at, err := before.Location(3); err != types.E_NONE || at != 1 {
		t.Fatalf("snapshot location = #%d (%v), want original #1", at, err)
	}
	if got := s.historyLen(1); got == 0 {
		t.Fatal("old numbered slot lost its reachable image")
	}
	if got := s.historyLen(2); got != 1 {
		t.Fatalf("parent and location share one pre-recycle image, got %d", got)
	}
	before.Release()
	if got := s.HistoryStats().Entries; got != 0 {
		t.Fatalf("retained %d images after releasing the pre-renumber snapshot", got)
	}
}

func TestNumberedHistoryKeepsUnpublishedRetirement(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	before := s.BeginSnapshot(0)
	future := s.BeginSnapshot(before.readTS + 2)
	defer future.Release()

	s.mu.RLock()
	s.commitMu.Lock()
	defer s.mu.RUnlock()
	defer s.commitMu.Unlock()
	old := s.load(0)
	newImage := cloneObjectForReadTxn(old)
	ts := s.clock.Load() + 1
	newImage.setName("replacement")
	stampObjectScalar(newImage, ts)
	writes := writeSet{entries: []objectWrites{{id: 0, old: old, img: newImage}}}
	s.publishObjectImages(&writes, ts)
	// A release cannot retire a timestamp that the commit has yet to publish.
	// Holding the retirement queue proves it also avoids unnecessary work.
	s.history.queue(0).mu.Lock()
	released := make(chan struct{})
	go func() {
		before.Release()
		close(released)
	}()
	select {
	case <-released:
		s.history.queue(0).mu.Unlock()
	case <-time.After(5 * time.Second):
		s.history.queue(0).mu.Unlock()
		<-released
		t.Fatal("release waited for the queue before the replacement was visible")
	}
	if got := s.historyLen(0); got != 1 {
		t.Fatalf("retained %d images before the new publication was visible, want 1", got)
	}
	if got := s.historyFloor(); got >= ts {
		t.Fatalf("floor %d crossed unpublished timestamp %d", got, ts)
	}
	s.clock.Store(ts)
	s.pruneNumberedRetirements()
	if got := s.historyLen(0); got != 0 {
		t.Fatalf("retained %d images after publishing the replacement", got)
	}
}
