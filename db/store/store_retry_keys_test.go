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
	guard, err := s.retryKeys.reserve(context.Background(), []propertyWriteKey{a, b}, 1, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Release()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.retryKeys.reserve(canceled, []propertyWriteKey{b, a}, 2, 2, false); !errors.Is(err, context.Canceled) {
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
		first, err := q.reserve(ctx, []propertyWriteKey{a}, 1, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		grants := make(chan *RetryGuard, 4)
		for _, id := range []int64{4, 3, 2} {
			go func() {
				keys := []propertyWriteKey{a, b}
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
		if g, err := q.reserve(ctx, []propertyWriteKey{b}, 5, 5, true); g != nil || err != nil {
			t.Fatalf("input queued or cut in front: %v %v", g, err)
		}
		free, err := q.reserve(ctx, []propertyWriteKey{{3, "c"}}, 6, 6, true)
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
		first, _ := s.retryKeys.reserve(ctx, []propertyWriteKey{a}, 1, 1, false)
		second, _ := s.retryKeys.reserve(ctx, []propertyWriteKey{b}, 2, 2, false)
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
