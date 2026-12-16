package store

import (
	"context"
	"errors"
	"testing"
)

func TestRetryKeysLimitOnlyConflictingPublications(t *testing.T) {
	s := new(Store)
	a := propertyWriteKey{7, "network_state"}
	b := propertyWriteKey{8, "network_state"}
	guard, err := s.retryKeys.reserve(context.Background(), []propertyWriteKey{a, b}, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Release()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.retryKeys.reserve(canceled, []propertyWriteKey{b, a}, 2, 2); !errors.Is(err, context.Canceled) {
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
