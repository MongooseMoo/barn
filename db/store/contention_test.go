package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestContentionWAIF(t *testing.T) {
	for _, reason := range []string{"value-changed", "same-value", "membership-changed", "whole-image", "entry-changed"} {
		t.Run(reason, func(t *testing.T) {
			s := atomicityFixture(t, 2)
			mustDefine(t, s.DirectTxn(), 0, ":n", 0)
			mustDefine(t, s.DirectTxn(), 0, ":data", 0)
			s.SetConflictCensusTracking(true)
			secret := types.NewStr("private key")
			data := types.NewMap([][2]types.Value{{secret, types.NewInt(2)}})
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5)).SetProperty("data", data)
			a := s.BeginSnapshot(0)
			defer a.Release()
			a.SetConflictLabel(100, "say")
			a.SetConflictOrigin(7, 1)
			reader := &stubSite{site: ConflictSite{Obj: 7, Verb: "hear", Line: 15}, ticks: 140}
			a.SetConflictSiteFunc(reader.fn)
			name, next := "n", types.NewInt(7)
			switch reason {
			case "whole-image":
				_, ec := a.WaifProperties(w)
				requireNone(t, "whole", ec)
			case "entry-changed":
				name = "data"
				_, ec := a.WaifClass(w)
				requireNone(t, "class", ec)
				v, ok := a.ProjectWaif(w, name, nil, types.None, types.None, false)
				if !ok {
					t.Fatal("projection refused")
				}
				a.ObserveWaifKey(w, name, v, secret, false)
				next = data.MapSet(secret, next)
			case "membership-changed":
				name = "missing"
				if _, found, ec := a.WaifProperty(w, name); found || ec != types.E_NONE {
					t.Fatal("expected absent field")
				}
			default:
				waifNumber(t, a, w, 5)
				if reason == "same-value" {
					// A same-value write publishes nothing, so the reader loses
					// only to an A-B-A: another value, then the original back.
					requireNone(t, "change", s.DirectTxn().SetWaifProperty(w, name, types.NewInt(6)))
					next = types.NewInt(5)
				}
			}
			mustSet(t, a, 1, "n", 1)
			b := s.BeginSnapshot(0)
			defer b.Release()
			b.SetConflictLabel(11, "wake")
			b.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 11, Verb: "update", Line: 29}}).fn)
			requireNone(t, "stage", b.SetWaifProperty(w, name, next))
			mustCommit(t, b)
			reader.ticks = 950
			if a.Commit() != types.E_INVARG || !a.ValidationFailed() {
				t.Fatal("missing loss")
			}
			if len(s.ConflictCensus().Contention.Edges) != 0 {
				t.Fatal("terminal loss counted before retry decision")
			}
			a.NoteDiscardedAttempt(800)
			c := s.ConflictCensus().Contention
			if c.Sole != (RetryCost{1, 800}) || len(c.Edges) != 1 {
				t.Fatalf("bad totals %+v", c)
			}
			e := c.Edges[0]
			if e.Reason != reason || !e.WriterKnown || e.Writer.Verb != "wake" || e.ReadSite.Line != 15 || e.ExampleReadTick != 140 || e.ExampleLossTick != 950 || e.Reader.Obj != 7 || e.Sole.Ticks != 800 || e.ExampleIdentity != w.WaifIdentity().String() {
				t.Fatalf("bad edge %+v", e)
			}
			if reason != "whole-image" && (e.Field != name || e.WriteSite.Line != 29) {
				t.Fatalf("bad field %+v", e)
			}
			raw, err := json.Marshal(c)
			if err != nil || strings.Contains(string(raw), "private key") || (reason == "entry-changed" && e.ExampleKey == "") {
				t.Fatal("missing or unsafe map token", err)
			}
			s.ResetConflictCensus()
			if len(s.ConflictCensus().Contention.Edges) != 0 || len(c.Edges) != 1 {
				t.Fatal("reset did not detach snapshot")
			}
		})
	}
}

func TestContentionSharedRetry(t *testing.T) {
	s := atomicityFixture(t, 2)
	s.SetConflictCensusTracking(true)
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer a.Release()
	defer b.Release()
	a.SetConflictOrigin(7, 1)
	a.SetConflictTask(41)
	a.SetConflictLabel(70, "say")
	b.SetConflictOrigin(8, 1)
	b.SetConflictTask(42)
	b.SetConflictLabel(80, "wake")
	for _, id := range []types.ObjID{0, 1} {
		mustSet(t, a, id, "n", 2)
		mustSet(t, b, id, "n", 3)
	}
	mustCommit(t, b)
	if a.Commit() != types.E_INVARG {
		t.Fatal("expected loss")
	}
	a.NoteDiscardedAttempt(123)
	c := s.ConflictCensus().Contention
	if c.Shared != (RetryCost{1, 123}) || c.Sole.Ticks != 0 || len(c.Edges) != 2 {
		t.Fatalf("shared cost %+v", c)
	}
	if len(c.Pairs) != 1 || c.Pairs[0].Involved != (RetryCost{1, 123}) || c.Pairs[0].OnlyPair.Ticks != 123 || c.Pairs[0].Publisher.Obj != 8 {
		t.Fatalf("pair charged twice or misidentified: %+v", c.Pairs)
	}
	for _, e := range c.Edges {
		if e.Involved.Ticks != 123 || e.Sole.Ticks != 0 || e.ExampleReaderTask != 41 || e.ExampleWriterTask != 42 {
			t.Fatal(e)
		}
	}
}

func TestContentionDisabledAndUnattributed(t *testing.T) {
	s := atomicityFixture(t, 2)
	tx := s.BeginSnapshot(0)
	tx.NoteDiscardedAttempt(100)
	s.SetConflictCensusTracking(true)
	tx.NoteDiscardedAttempt(9)
	if c := s.ConflictCensus().Contention; c.Unattributed != (RetryCost{1, 9}) {
		t.Fatal(c)
	}
	s.ResetConflictCensus()
	tx.Release()
	s.SetConflictCensusTracking(true)
	tx = s.BeginSnapshot(0)
	defer tx.Release()
	tx.NoteDiscardedAttempt(55)
	if c := s.ConflictCensus().Contention; c.Unattributed != (RetryCost{1, 55}) || len(c.Edges) != 0 {
		t.Fatal(c)
	}
}

func TestContentionExternalFirstWriter(t *testing.T) {
	s := atomicityFixture(t, 1)
	s.SetConflictCensusTracking(true)
	a := s.BeginSnapshot(0)
	defer a.Release()
	a.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 22, Verb: "play", Line: 5}}).fn)
	catalog := s.SQLiteDatabase(nil)
	a.NoteSQLiteRead(catalog.Snapshot(), 3)
	b := s.BeginSnapshot(0)
	// This intervening private write must not appear as the file publisher.
	s.FinishSQLite(b.CaptureExternalWriter(2), false, &SQLiteActivity{Write: true, RowsChanged: true}, s.SQLiteDatabase(nil))
	b.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 33, Verb: "save", Line: 17}}).fn)
	b.SetConflictLabel(33, "save")
	w := b.CaptureExternalWriter(9)
	b.Release()
	s.FinishSQLite(w, false, &SQLiteActivity{Write: true, RowsChanged: true}, catalog)
	s.BumpExternalWrites()
	if a.Commit() != types.E_INVARG {
		t.Fatal("external read must still conflict")
	}
	a.NoteDiscardedAttempt(300)
	c := s.ConflictCensus().Contention
	if len(c.Edges) != 1 {
		t.Fatal(c)
	}
	e := c.Edges[0]
	if e.Name != "read-handle-3" || e.Field != "publisher-handle-9" || e.Reason != "external-write-capable-rows-changed" || e.ReadSite.Line != 5 || e.WriteSite.Line != 17 || e.Writer.Verb != "save" {
		t.Fatal(e)
	}
}

// One sample publishes one mutation and discards one stale reader. Neither
// branch depends on timing a race to obtain the same number of conflicts.
func BenchmarkContentionObserver(b *testing.B) {
	for _, mode := range []string{"off", "on"} {
		b.Run(mode, func(b *testing.B) {
			s := claimFixture(b, 1)
			s.SetConflictCensusTracking(mode == "on")
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			read := (&stubSite{site: ConflictSite{Obj: 7, Verb: "read", Line: 4}, ticks: 160}).fn
			write := (&stubSite{site: ConflictSite{Obj: 8, Verb: "write", Line: 12}}).fn
			b.ReportAllocs()
			var i int64
			for b.Loop() {
				i++
				a, other := s.BeginSnapshot(0), s.BeginSnapshot(0)
				a.SetConflictSiteFunc(read)
				other.SetConflictSiteFunc(write)
				if _, found, ec := a.WaifProperty(w, "n"); ec != types.E_NONE || !found {
					b.Fatal(ec)
				}
				if ec := a.SetPropertyValue(0, "n", types.NewInt(i)); ec != types.E_NONE {
					b.Fatal(ec)
				}
				if ec := other.SetWaifProperty(w, "n", types.NewInt(i)); ec != types.E_NONE {
					b.Fatal(ec)
				}
				if other.Commit() != types.E_NONE || a.Commit() != types.E_INVARG || !a.ValidationFailed() {
					b.Fatal("expected one publish and one stale reader")
				}
				a.NoteDiscardedAttempt(160)
				a.Release()
				other.Release()
			}
			if mode == "on" && s.ConflictCensus().Contention.Sole.Ticks != i*160 {
				b.Fatal("lost costs")
			}
		})
	}
}

// A WAIF key's census row names who rewrote it, where the loser read it, and
// the class and field that changed, as a property key's row does.
func TestConflictDiagWAIFKeyNamesWriterReadSiteAndField(t *testing.T) {
	for _, field := range []string{"n", ""} {
		t.Run("field="+field, func(t *testing.T) {
			s := atomicityFixture(t, 2)
			s.SetConflictCensusTracking(true)
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			a.SetConflictLabel(100, "say")
			a.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 7, Verb: "hear", Line: 15}}).fn)
			b.SetConflictLabel(11, "wake")
			b.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 11, Verb: "update", Line: 29}}).fn)
			if field == "" {
				_, ec := a.WaifProperties(w)
				requireNone(t, "whole", ec)
			} else {
				waifNumber(t, a, w, 5)
			}
			mustSet(t, a, 1, "n", 1)
			requireNone(t, "stage", b.SetWaifProperty(w, "n", types.NewInt(7)))
			mustCommit(t, b)
			if a.Commit() != types.E_INVARG || !a.ValidationFailed() {
				t.Fatal("missing loss")
			}
			var row *ConflictCount
			census := s.ConflictCensus()
			for i := range census.Keys {
				if census.Keys[i].Kind == ConflictWaif {
					row = &census.Keys[i]
				}
			}
			if row == nil {
				t.Fatalf("no WAIF key in %+v", census.Keys)
			}
			d := row.Diag
			if d.UnknownWriters != 0 || len(d.Writers) != 1 || d.Writers[0].Label != (ConflictLabel{Obj: 11, Verb: "wake"}) ||
				d.Writers[0].Site != (ConflictSite{Obj: 11, Verb: "update", Line: 29}) {
				t.Fatalf("writer not named: %+v", d)
			}
			if d.UnknownReadSites != 0 || len(d.ReadSites) != 1 || d.ReadSites[0].Site != (ConflictSite{Obj: 7, Verb: "hear", Line: 15}) {
				t.Fatalf("read site not named: %+v", d)
			}
			if len(d.Fields) != 1 || d.Fields[0] != (ConflictFieldCount{Class: w.Class(), Field: field, Lost: 1}) {
				t.Fatalf("class and field not named: %+v", d.Fields)
			}
		})
	}
}
