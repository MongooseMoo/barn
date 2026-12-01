//go:build elle

package store

import (
	"testing"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func TestAnonymousReachabilityDuringHolderTransfer(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	source := mustCreate(t, d, 0, false)
	target := mustCreate(t, d, 0, false)
	anon := mustCreate(t, d, 0, true)
	mustDefine(t, d, source, "ref", 0)
	mustDefine(t, d, target, "ref", 0)
	if ec := d.SetPropertyValue(source, "ref", types.NewAnon(anon)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	check := func(phase string, holderID types.ObjID) {
		t.Helper()
		reachable := s.PersistentAnonymousReachability()
		if _, found := reachable[anon]; !found || len(reachable) != 1 {
			t.Errorf("%s: reachable = %v; want anonymous object %d", phase, reachable, anon)
		}
		if candidates := s.AnonymousRecycleCandidates(reachable, 0); len(candidates) != 0 {
			t.Errorf("%s: reachable object became a recycle candidate: %v", phase, candidates)
		}
		if holders := s.directRefs.snapshot(); len(holders) != 1 || holders[0].id != holderID {
			t.Errorf("%s: indexed holders = %v; want object %d", phase, holders, holderID)
		}
	}
	check("before", source)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetPropertyValue(source, "ref", types.NewInt(0)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.SetPropertyValue(target, "ref", types.NewAnon(anon)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	prepared := 0
	isolationprobe.SetPause(func(point string, _ []string) {
		if point == "commit/direct-ref-holder-prepared" {
			prepared++
			check("during", source)
		}
	})
	defer isolationprobe.SetPause(nil)
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if prepared != 2 {
		t.Fatalf("prepared %d holders, want two", prepared)
	}
	check("after", target)
}
