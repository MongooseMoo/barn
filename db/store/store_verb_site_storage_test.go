package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestVerbSiteStorageClearedOnRelease(t *testing.T) {
	s := siteWorld(t)
	warm := s.BeginSnapshot(0)
	warm.findVerb(2, "look", true)
	warm.Release()
	site := NewVerbCallSite()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, _, err := tx.findCallableVerbAt(site, 2, "look"); err != nil {
		t.Fatal(err)
	}
	records := tx.verbSites
	if records[site.slot].site != site {
		t.Fatal("the first call did not record the site")
	}
	tx.Release()
	if tx.verbSites != nil || *records != ([verbSiteSlots]verbSiteRecord{}) {
		t.Fatal("released site storage retained a record")
	}
}

func TestCanonicalPropertyReadSurvivesPublishingBoundary(t *testing.T) {
	s := siteWorld(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.PropertyValue(2, "P"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	key := propertyReadKey{objID: 2, name: "p"}
	oldVersion, seen := tx.propertyReads[key]
	if !seen {
		t.Fatal("mixed-case read did not record its canonical key")
	}
	if ec := tx.SetPropertyValue(2, "P", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	next, published, ec := tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE || !published {
		t.Fatalf("boundary = %v, published = %v", ec, published)
	}
	defer next.Release()
	if got, seen := next.propertyReads[key]; !seen || got <= oldVersion {
		t.Fatalf("carried property version = %d, seen = %v; want after %d", got, seen, oldVersion)
	}
	if ec := s.DirectTxn().SetPropertyValue(2, "p", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, _, ec := next.CommitAndRenewCarryingReads(); ec != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("boundary after a newer write = %v, validation failed = %v", ec, next.ValidationFailed())
	}
}

func BenchmarkFirstStaticVerbDispatch(b *testing.B) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	verb := NewVerb([]string{"look"}, 0, VerbRead|VerbExecute, VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 1;"})
	if _, ec := s.AddVerb(0, verb); ec != types.E_NONE {
		b.Fatal(ec)
	}
	warm := s.BeginSnapshot(0)
	warm.findVerb(0, "look", true)
	warm.Release()
	site := NewVerbCallSite()
	b.ReportAllocs()
	for b.Loop() {
		tx := s.BeginSnapshot(0)
		_, _, err := tx.FindCallableVerbAt(site, 0, "look")
		tx.Release()
		if err != nil {
			b.Fatal(err)
		}
	}
}
