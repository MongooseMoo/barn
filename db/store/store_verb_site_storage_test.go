package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestVerbSiteAcrossPropertyWrites(t *testing.T) {
	s := siteWorld(t)
	warm := s.BeginSnapshot(0)
	warm.findVerb(2, "look", true)
	warm.Release()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	site := NewVerbCallSite()
	check := func() *Verb {
		t.Helper()
		v, definer, err := tx.findCallableVerbAt(site, 2, "look")
		if err != nil || definer != 0 {
			t.Fatalf("look = #%d, %v", definer, err)
		}
		return v
	}
	original := check()
	record := &tx.verbSites[site.slot]
	if record.site != site || record.local.memo == nil {
		t.Fatal("expected shared memo hit")
	}
	mustOK(t, tx.SetPropertyValue(2, "p", types.NewInt(7)))
	if record.gen != tx.verbResolveGen || tx.verbResolve[record.key].memo != record.local.memo {
		t.Fatal("property write dropped the dispatch record")
	}
	if check() != original || record.local.memoSeen != verbMemoReplayed {
		t.Fatal("first writer lookup did not replay the precise scan marks")
	}
	mustOK(t, tx.SetObjectName(0, "new name"))
	if record.gen != tx.verbResolveGen || check() != original {
		t.Fatal("renaming the definer invalidated its verb")
	}
	mustOK(t, tx.SetVerbCode(0, "look", []string{"return 8;"}))
	if got := check(); got == original || len(got.code) != 1 || got.code[0] != "return 8;" {
		t.Fatal("site still returned the old code")
	}
}

func TestDispatchKeyAllocations(t *testing.T) {
	s := siteWorld(t)
	vk := verbResolveKey{objID: 2, name: "look", requireExecute: true}
	pk := propResolveKey{objID: 2, name: "p"}
	s.verbMemo().Store(vk, &verbDispatchMemoEntry{})
	s.props.entries().Store(pk, &propMemoEntry{})
	if n := testing.AllocsPerRun(100, func() {
		_, verb := s.verbMemo().Load(vk)
		_, prop := s.props.entries().Load(pk)
		if !verb || !prop || !matchVerbNameLowered("lo*ok", "loo") {
			t.Fatal("missing key or abbreviation")
		}
	}); n != 0 {
		t.Fatalf("shared lookups and alias check allocated %.0f times", n)
	}
}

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
