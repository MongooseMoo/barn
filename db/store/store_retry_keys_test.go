package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/MongooseMoo/barn/types"
)

func TestRetryKeysLimitOnlyConflictingPublications(t *testing.T) {
	s := new(Store)
	a := propertyWriteKey{7, "network_state"}
	b := propertyWriteKey{8, "network_state"}
	guard, err := s.retryKeys.reserve(context.Background(), []retryKey{retryProperty(a), retryProperty(b)}, 1, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Release()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.retryKeys.reserve(canceled, []retryKey{retryProperty(b), retryProperty(a)}, 2, 2, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("overlapping reservation returned %v", err)
	}
	tx := &StoreTxn{store: s, commitControl: &CommitControl{Context: canceled}, propertyWrites: map[propertyWriteKey]*propertyWrite{{9, "network_state"}: {}}}
	if err := tx.waitForRetryKeys(); err != nil {
		t.Fatalf("unrelated commit waited: %v", err)
	}
	tx.propertyWrites[b] = new(propertyWrite)
	if err := tx.waitForRetryKeys(); !errors.Is(err, context.Canceled) {
		t.Fatalf("contended publication did not wait: %v", err)
	}
	tx.commitControl.Foreground = true
	if err := tx.waitForRetryKeys(); err != nil {
		t.Fatalf("foreground waited behind a background retry: %v", err)
	}
	tx.commitControl.Foreground = false
	tx.commitControl.Retry = guard
	if err := tx.waitForRetryKeys(); err != nil {
		t.Fatalf("owner waited for itself: %v", err)
	}
	guard.Release()
	tx.commitControl.Retry = nil
	if err := tx.waitForRetryKeys(); err != nil {
		t.Fatalf("released key still blocked: %v", err)
	}
}

func TestRetryKeysGiveOldestSlicePriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := new(retryKeyTable)
		a, b := propertyWriteKey{1, "a"}, propertyWriteKey{2, "b"}
		ctx := context.Background()
		first, err := q.reserve(ctx, []retryKey{retryProperty(a)}, 1, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		grants := make(chan *RetryGuard, 4)
		for _, id := range []int64{4, 3, 2} {
			go func() {
				keys := []retryKey{retryProperty(a), retryProperty(b)}
				if id%2 == 0 {
					slices.Reverse(keys)
				}
				g, err := q.reserve(ctx, keys, id, id, false)
				if err != nil {
					t.Error(err)
					return
				}
				grants <- g
			}()
			synctest.Wait()
		}
		if g, err := q.reserve(ctx, []retryKey{retryProperty(b)}, 5, 5, true); g != nil || err != nil {
			t.Fatalf("input queued or cut in front: %v %v", g, err)
		}
		free, err := q.reserve(ctx, []retryKey{retryProperty(propertyWriteKey{3, "c"})}, 6, 6, true)
		if err != nil || free == nil {
			t.Errorf("unrelated background waiters rejected a foreground reservation: %v", err)
		}
		free.Release()
		first.Release()
		for _, want := range []int64{2, 3, 4} {
			g := <-grants
			if g.id != want {
				t.Fatalf("got %d before %d", g.id, want)
			}
			g.Release()
		}
	})
}

func TestRetryKeysCrossedPublications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		ctx := context.Background()
		a, b := propertyWriteKey{1, "a"}, propertyWriteKey{2, "b"}
		first, _ := s.retryKeys.reserve(ctx, []retryKey{retryProperty(a)}, 1, 1, false)
		second, _ := s.retryKeys.reserve(ctx, []retryKey{retryProperty(b)}, 2, 2, false)
		defer first.Release()
		defer second.Release()
		writer := func(g *RetryGuard) *StoreTxn {
			return &StoreTxn{store: s, commitControl: &CommitControl{Context: ctx, Retry: g},
				propertyWrites: map[propertyWriteKey]*propertyWrite{a: {}, b: {}}}
		}
		done := make(chan error, 1)
		go func() { done <- writer(second).waitForRetryKeys() }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("second holder bypassed first holder")
		default:
		}
		// The first writer must not deadlock on the second writer's key.
		if err := writer(first).waitForRetryKeys(); err != nil {
			t.Fatal(err)
		}
		first.Release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestRetryKeysPartialOwners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := new(retryKeyTable)
		whole := retryProperty(propertyWriteKey{0, "m"})
		entry := func(name string) retryKey { k := whole; v := types.NewStr(name); k.part = &v; return k }
		reserve := func(k retryKey, id int64, try bool) *RetryGuard {
			guard, err := q.reserve(t.Context(), []retryKey{k}, id, id, try)
			if err != nil {
				t.Error(err)
			}
			return guard
		}
		left, right := reserve(entry("A"), 1, true), reserve(entry("b"), 2, true)
		if left == nil || right == nil || reserve(entry("a"), 3, true) != nil || reserve(whole, 4, true) != nil {
			t.Fatal("expected independent entry owners, with case aliases and whole writes excluded")
		}
		grant := make(chan *RetryGuard, 1)
		go func() { grant <- reserve(whole, 5, false) }()
		synctest.Wait()
		left.Release()
		synctest.Wait()
		if len(grant) != 0 || reserve(entry("c"), 6, true) != nil {
			t.Fatal("jumped the pending whole-map reservation")
		}
		right.Release()
		synctest.Wait()
		if len(grant) != 1 {
			t.Fatal("whole-map reservation did not acquire after both owners left")
		}
		owner := <-grant
		if reserve(entry("a"), 7, true) != nil {
			t.Fatal("entry bypassed whole-map owner")
		}
		owner.Release()
		if len(q.held) != 0 || q.active.Load() != 0 {
			t.Fatal("reservation leak")
		}
	})
}

// Exercise real validation losses with diagnostics disabled, as in an
// ordinary input slice. A cancelled writer exposes precisely which keys wait.

func TestRetryKeysFromValidation(t *testing.T) {
	for _, kind := range []string{"map", "scalar", "relationship", "waif"} {
		t.Run(kind, func(t *testing.T) {
			s := claimFixture(t, 4)
			w := types.NewWaif(0, 0).SetProperty("a", types.NewInt(0))
			failed := s.BeginSnapshot(0)
			defer failed.Release()
			failed.BindCommitControl(&CommitControl{})
			switch kind {
			case "map":
				keyedRead(t, failed, "One")
			case "scalar":
				_, ec := failed.ObjectName(0)
				mustOK(t, ec)
			case "relationship":
				_, ec := failed.Location(0)
				mustOK(t, ec)
			case "waif":
				_, _, ec := failed.WaifProperty(w, "a")
				mustOK(t, ec)
			}
			mustSet(t, failed, 3, "n", 1)
			stage := func(tx *StoreTxn, same bool, n int64) {
				switch kind {
				case "map":
					key := "two"
					if same {
						key = "one"
					}
					keyedWrite(t, tx, key, n)
				case "scalar", "relationship":
					if same == (kind == "scalar") {
						mustOK(t, tx.SetObjectName(0, string(rune('a'+n))))
					} else {
						mustOK(t, tx.MoveObject(0, types.ObjID(n), 0))
					}
				case "waif":
					key := "b"
					if same {
						key = "a"
					}
					mustOK(t, tx.SetWaifProperty(w, key, types.NewInt(n)))
				}
			}
			winner := s.BeginSnapshot(0)
			defer winner.Release()
			stage(winner, true, 1)
			mustCommit(t, winner)
			if ec := failed.Commit(); ec != types.E_INVARG {
				t.Fatalf("validation = %v, want E_INVARG", ec)
			}
			for _, c := range failed.Conflicts() {
				if c.retryPart != nil {
					t.Fatal("private reservation escaped the failed attempt")
				}
			}
			guard, err := failed.ReserveConflicts(t.Context(), 1, 1)
			if guard == nil || err != nil {
				t.Fatalf("missing reservation for %v: %v", failed.meta.conflicts, err)
			}
			defer guard.Release()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			for _, same := range []bool{true, false} {
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				stage(tx, same, 2)
				tx.BindCommitControl(&CommitControl{Context: ctx})
				if err := tx.waitForRetryKeys(); errors.Is(err, context.Canceled) != same {
					t.Fatalf("same=%t wait=%v", same, err)
				}
			}
			if kind == "map" {
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				mustOK(t, tx.SetPropertyValue(0, "m", types.NewMap(nil)))
				tx.BindCommitControl(&CommitControl{Context: ctx})
				if !errors.Is(tx.waitForRetryKeys(), context.Canceled) {
					t.Fatal("whole map bypassed entry reservation")
				}
			}
		})
	}
}

func TestRetryKeysCarryWaifAndSlot(t *testing.T) {
	s := new(Store)
	id := types.NewWaif(0, 0).WaifIdentity()
	control := &CommitControl{Foreground: true}
	tx := &StoreTxn{store: s, commitControl: control}
	tx.ensureMeta().conflicts = []ReadConflict{{Kind: ConflictWaif, ObjID: types.ObjNothing, Name: id.String()}}
	first, err := tx.ReserveConflicts(context.Background(), 1, 1)
	if err != nil || first == nil {
		t.Fatal("missing WAIF reservation", err)
	}
	first.Release()
	tx.meta.conflicts = []ReadConflict{{Kind: ConflictProperty, ObjID: 7, Name: "network_state"}}
	second, err := tx.ReserveConflicts(context.Background(), 1, 1)
	if err != nil || second == nil {
		t.Fatal("missing second reservation", err)
	}
	defer second.Release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	writer := &StoreTxn{store: s, commitControl: &CommitControl{Context: ctx}, waifs: map[types.WaifIdentity]*waifTxnImage{id: {staged: map[string]types.Value{}}}}
	if !errors.Is(writer.waitForRetryKeys(), context.Canceled) || len(second.keys) != 2 {
		t.Fatal("lost the earlier WAIF dependency")
	}
}

// Both waits for another task's retry report that the slice stands still, for as
// long as they last.
func TestRetryKeyWaitsReportAnIdlePermit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		key := propertyWriteKey{1, "a"}
		idle, waits := 0, 0
		control := &CommitControl{Context: t.Context(), Idle: func() func() {
			idle++
			waits++
			return func() { idle-- }
		}}
		tx := &StoreTxn{store: s, commitControl: control, propertyWrites: map[propertyWriteKey]*propertyWrite{key: {}}}
		reserve := func() (*RetryGuard, error) {
			return s.retryKeys.reserveIdle(t.Context(), []retryKey{retryProperty(key)}, 2, 2, false, control.Idle)
		}
		for name, wait := range map[string]func(){
			"publish": func() {
				if err := tx.waitForRetryKeys(); err != nil {
					t.Error(err)
				}
			},
			"reserve": func() {
				g, err := reserve()
				if err != nil {
					t.Error(err)
				}
				g.Release()
			},
		} {
			waits = 0
			first, _ := s.retryKeys.reserve(t.Context(), []retryKey{retryProperty(key)}, 1, 1, false)
			done := make(chan struct{})
			go func() { wait(); close(done) }()
			synctest.Wait()
			if idle != 1 {
				t.Fatalf("%s: idle=%d while it waits", name, idle)
			}
			first.Release()
			<-done
			if idle != 0 || waits != 1 {
				t.Fatalf("%s: idle=%d waits=%d after it", name, idle, waits)
			}
		}
		waits = 0
		g, _ := reserve()
		g.Release()
		if waits != 0 {
			t.Fatal("a free key counted as a wait")
		}
	})
}

// Tasks that lost on a database read only have to keep writers out: they hold
// their reservations side by side, and a write waits for all of them.
func TestDatabaseRetriesHoldOffOnlyDatabaseWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		lost := func(id int64) *RetryGuard {
			tx := &StoreTxn{store: s, commitControl: new(CommitControl)}
			tx.ensureMeta().conflicts = []ReadConflict{{Kind: ConflictExternal, ObjID: types.ObjNothing, Name: "database-1"}}
			guard, err := tx.ReserveConflicts(t.Context(), id, id)
			if err != nil || guard == nil {
				t.Fatalf("reservation %d = %v, %v", id, guard, err)
			}
			return guard
		}
		first, second := lost(1), lost(2)
		writer := &StoreTxn{store: s, commitControl: &CommitControl{Context: t.Context()}, propertyWrites: map[propertyWriteKey]*propertyWrite{{1, "a"}: {}}}
		if err := writer.waitForRetryKeys(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- writer.WaitForDatabaseRetries() }()
		first.Release()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("a write passed a held reservation: %v", err)
		default:
		}
		second.Release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		third := lost(3)
		defer third.Release()
		writer.commitControl.Foreground = true
		if err := writer.WaitForDatabaseRetries(); err != nil {
			t.Fatalf("a command waited behind a background retry: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		writer.commitControl = &CommitControl{Context: ctx}
		writer.gateExempt = true
		if err := writer.WaitForDatabaseRetries(); err != nil {
			t.Fatalf("the exclusive gate's holder waited for a task that needs the gate: %v", err)
		}
		writer.gateExempt = false
		if err := writer.WaitForDatabaseRetries(); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled wait = %v", err)
		}
	})
}
