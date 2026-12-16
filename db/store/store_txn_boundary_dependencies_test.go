package store

import (
	"context"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestNumberedChildrenReadSurvivesRenewal(t *testing.T) {
	for _, boundary := range []string{"hot", "commit", "own-publication"} {
		t.Run(boundary, func(t *testing.T) {
			s, counter, parent := hotReadFixture(t)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if _, ec := tx.NumberedChildren(parent); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if boundary == "own-publication" {
				if _, ec := tx.CreateObject([]types.ObjID{parent}, 0); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			var next *StoreTxn
			if boundary == "hot" {
				commitValue(t, s, counter, "handle", types.NewInt(7))
				var ec types.ErrorCode
				_, ec, next = tx.FindPropertyRenewing(counter, "handle")
				if ec != types.E_NONE || next == tx {
					t.Fatalf("hot renewal = %v, same transaction = %t", ec, next == tx)
				}
			} else {
				var ec types.ErrorCode
				next, _, ec = tx.CommitAndRenewCarryingReads()
				if ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			defer next.Release()
			if ec := next.validateReads(); ec != types.E_NONE {
				t.Fatalf("renewal left a stale read: %v %+v", ec, next.Conflicts())
			}
			if _, ec := s.DirectTxn().CreateObject([]types.ObjID{parent}, 0); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := next.SetObjectName(counter, "depends on children"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ec := next.Commit()
			conflicts := next.Conflicts()
			if ec != types.E_INVARG || len(conflicts) != 1 || conflicts[0].Kind != ConflictChildren || conflicts[0].ObjID != parent {
				t.Fatalf("renewed commit after numbered create: %v %+v", ec, conflicts)
			}
		})
	}
}

func TestBoundaryRenewCarriesPropertyMemoMiss(t *testing.T) {
	s := propMemoStore(t)
	warmPropMemo(t, s, 2, "missing")
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.PropertyValue(2, "missing"); ec != types.E_PROPNF || !tx.usedPropMemo {
		t.Fatalf("property lookup = %v, memo hit = %v", ec, tx.usedPropMemo)
	}
	next, _, ec := tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	defer next.Release()
	if ec := s.DirectTxn().DefineProperty(0, "missing", NewProperty(types.NewInt(1), 0, PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	writeW(t, next, 1)
	if ec := next.Commit(); ec != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("commit after defining the missing property = %v, validation failed = %v", ec, next.ValidationFailed())
	}
}

func TestBoundaryRenewCarriesTaskRows(t *testing.T) {
	for _, tc := range []struct {
		name     string
		publish  bool
		change   bool
		conflict bool
	}{
		// A row read but not written still conflicts when it changes outside the gate.
		{name: "untouched", change: true, conflict: true},
		{name: "own publication", publish: true},
		// Once the boundary publishes a row the transaction wrote, the transaction
		// is serialized before any later writer of that row: its earlier read is
		// subsumed by its own write, so a later change cannot invalidate it.
		{name: "publication followed by registration", publish: true, change: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoundaryRenewStore(t)
			s.PutTaskRow(1, TaskRow{Status: TaskRowSuspended})
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if row, ok := tx.ReadTaskRow(1); !ok || row.Status != TaskRowSuspended {
				t.Fatalf("task row = %+v, present = %v", row, ok)
			}
			grant, err := s.AcquireExclusive(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer grant.Release()
			tx.BindExclusiveGrant(grant)
			if tc.publish {
				tx.StageTaskRow(1, TaskRow{Status: TaskRowQueued})
				if tc.change {
					// Registration bypasses the gate and can happen before renewal
					// returns, even after the boundary published its own row.
					s.SetTaskRowObserver(func([]PublishedTaskRow) {
						s.PutTaskRow(1, TaskRow{Status: TaskRowRunning})
					})
				}
			}
			next, published, ec := tx.CommitAndRenewCarryingReads()
			if ec != types.E_NONE || published != tc.publish {
				t.Fatalf("renewal = %v, published = %v", ec, published)
			}
			defer next.Release()
			if tc.change && !tc.publish {
				s.RemoveTaskRow(1)
			}
			if !tc.publish {
				if row, ok := next.ReadTaskRow(1); !ok || row.Status != TaskRowSuspended {
					t.Errorf("carried task row = %+v, present = %v; want the first observation", row, ok)
				}
			}
			next.StageTaskRow(2, TaskRow{Status: TaskRowRunning})
			want := types.E_NONE
			if tc.conflict {
				want = types.E_INVARG
			}
			if ec := next.Commit(); ec != want || next.ValidationFailed() != tc.conflict {
				t.Fatalf("commit = %v, validation failed = %v, want %v", ec, next.ValidationFailed(), want)
			}
			if _, found := s.TaskRow(2); found == tc.conflict {
				t.Fatalf("dependent row published = %v, validation conflict expected = %v", found, tc.conflict)
			}
		})
	}
}

func TestBoundaryRenewExternalEpoch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		exclusive bool
		want      types.ErrorCode
	}{
		{name: "ungated", want: types.E_INVARG},
		{name: "exclusive effect", exclusive: true, want: types.E_NONE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBoundaryRenewStore(t)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			s.BumpExternalWrites()
			tx.NoteExternalRead(s.ExternalWrites())
			if tc.exclusive {
				grant, err := s.AcquireExclusive(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				defer grant.Release()
				tx.BindExclusiveGrant(grant)
			}
			next, published, ec := tx.CommitAndRenewCarryingReads()
			if ec != types.E_NONE || published {
				t.Fatalf("renewal = %v, published = %v", ec, published)
			}
			defer next.Release()
			s.BumpExternalWrites()
			next.StageTaskRow(2, TaskRow{Status: TaskRowRunning})
			if ec := next.Commit(); ec != tc.want || next.ValidationFailed() != (tc.want != types.E_NONE) {
				t.Fatalf("commit = %v, validation failed = %v, want %v", ec, next.ValidationFailed(), tc.want)
			}
		})
	}
}

// The renewed transaction carries a keyed read on the map the boundary
// republished as a keyed read, not a whole one: its own publication is no
// conflict, a later change to the entry it read is.
func TestBoundaryRenewCarriesKeyedReadsOnRepublishedMap(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(map[bool]string{false: "own-publication", true: "later-conflict"}[change], func(t *testing.T) {
			store := mapKeyStore(t, kv("a", 1), kv("b", 2))
			if ec := store.DirectTxn().DefineProperty(0, "later", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := store.BeginSnapshot(0)
			if value, present := keyedRead(t, tx, "a"); !present || value.Int() != 1 {
				t.Fatalf("keyed observation=%v present=%v", value, present)
			}
			keyedWrite(t, tx, "b", 3)
			next, published, ec := tx.CommitAndRenewCarryingReads()
			if ec != types.E_NONE || !published {
				t.Fatalf("renew=%v published=%v", ec, published)
			}
			defer next.Release()
			if _, whole := next.propertyReads.get(propertyReadKey{objID: 0, name: "m"}); len(next.mapKeys) != 1 || whole {
				t.Fatalf("keyed dependency not carried keyed: keyed=%d whole=%v", len(next.mapKeys), whole)
			}
			if change {
				writer := store.BeginSnapshot(0)
				defer writer.Release()
				keyedWrite(t, writer, "a", 4)
				if ec := writer.Commit(); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			if ec := next.SetPropertyValue(0, "later", types.NewInt(5)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ec = next.Commit()
			if (!change && ec != types.E_NONE) || (change && (ec != types.E_INVARG || !next.ValidationFailed())) {
				t.Fatalf("change=%v commit=%v validationFailure=%v", change, ec, next.ValidationFailed())
			}
		})
	}
}
