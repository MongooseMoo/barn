//go:build elle

package store

import (
	"testing"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func TestResetMaxObjectReuseKeepsTombstoneUntilPublicationClock(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	id := createObjectForResetTest(t, s.DirectTxn())
	if err := s.Recycle(id); err != nil {
		t.Fatal(err)
	}
	s.ResetMaxObject()
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	if got := createObjectForResetTest(t, writer); got != id {
		t.Fatalf("staged create = #%d, want #%d", got, id)
	}
	if ec := writer.DefineProperty(id, "marker", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	var beforeClock *StoreTxn
	defer func() {
		if beforeClock != nil {
			beforeClock.Release()
		}
	}()
	checked := false
	isolationprobe.SetPause(func(point string, _ []string) {
		switch point {
		case "commit/timestamped":
			beforeClock = s.BeginSnapshot(0)
		case "commit/direct-ref-holder-prepared":
			if checked {
				return
			}
			checked = true
			if beforeClock == nil || beforeClock.readTS != writer.readTS || beforeClock.Valid(id) {
				t.Error("snapshot taken during the commit did not retain the recycled slot")
			}
			afterClock := s.BeginSnapshot(0)
			defer afterClock.Release()
			if afterClock.readTS <= writer.readTS || !afterClock.Valid(id) {
				t.Error("snapshot taken after the clock advanced did not see the replacement")
			}
		}
	})
	defer isolationprobe.SetPause(nil)
	mustCommit(t, writer)
	if !checked {
		t.Fatal("replacement did not reach the post-clock publication pause")
	}
	if !s.DirectTxn().Valid(id) {
		t.Fatal("replacement is absent after publication")
	}
}
