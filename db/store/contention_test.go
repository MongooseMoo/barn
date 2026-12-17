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
			s.SetConflictCensusTracking(true)
			secret := types.NewStr("private key")
			data := types.NewMap([][2]types.Value{{secret, types.NewInt(2)}})
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5)).SetProperty("data", data)
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			a.SetConflictLabel(100, "say")
			a.SetConflictOrigin(7, 1)
			reader := &stubSite{site: ConflictSite{Obj: 7, Verb: "hear", Line: 15}, ticks: 140}
			a.SetConflictSiteFunc(reader.fn)
			b.SetConflictLabel(11, "wake")
			b.SetConflictSiteFunc((&stubSite{site: ConflictSite{Obj: 11, Verb: "update", Line: 29}}).fn)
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
					next = types.NewInt(5)
				}
			}
			mustSet(t, a, 1, "n", 1)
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
	for _, e := range c.Edges {
		if e.Involved.Ticks != 123 || e.Sole.Ticks != 0 {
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
