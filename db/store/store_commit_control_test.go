package store

import (
	"context"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestCommitControlCarriesWithoutMetadata(t *testing.T) {
	s := NewStore()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waits := 0
	label := ConflictLabel{Obj: 11, Verb: "change"}
	control := CommitControl{
		Context: ctx,
		Label:   label,
		Waited:  func(time.Duration, bool) { waits++ },
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.BindCommitControl(&control)
	if tx.meta != nil || tx.conflictLabelValue() != label {
		t.Fatal("binding did not preserve the conflict label without metadata")
	}
	tx.StageTaskRow(17, TaskRow{Owner: 3, Status: TaskRowSuspended})
	if ec := tx.Commit(); ec != types.E_NONE || waits != 1 {
		t.Fatalf("commit = %v, waits = %d; want success and one wait notification", ec, waits)
	}
	next, _, ec := tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	defer next.Release()
	if tx.commitControl != nil || next.commitControl != &control || next.conflictLabelValue() != label {
		t.Fatal("renewal did not move the control and conflict label to the next transaction")
	}
	next.StageTaskRow(18, TaskRow{Owner: 3, Status: TaskRowSuspended})
	cancel()
	if ec := next.Commit(); ec != types.E_INTRPT || waits != 1 {
		t.Fatalf("canceled commit = %v, waits = %d; want interruption without another success", ec, waits)
	}
}

func TestCommitControlSurvivesHotRenewal(t *testing.T) {
	s, counter, _ := hotReadFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	control := CommitControl{Context: ctx, Label: ConflictLabel{Obj: 11, Verb: "change"}}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.BindCommitControl(&control)
	commitValue(t, s, counter, "handle", types.NewInt(1))
	_, ec, next := tx.FindPropertyRenewing(counter, "handle")
	if ec != types.E_NONE || next == tx {
		t.Fatalf("hot lookup = %v; renewed = %v", ec, next != tx)
	}
	defer next.Release()
	if next.commitContextOrBackground() != ctx || next.conflictLabelValue() != control.Label {
		t.Fatal("hot renewal lost the commit context or conflict identity")
	}
}

type slowCommitContext struct {
	context.Context
	delay time.Duration
}

func (ctx slowCommitContext) Done() <-chan struct{} {
	time.Sleep(ctx.delay)
	return ctx.Context.Done()
}

func TestCommitControlTimesObservedUncontendedAcquisition(t *testing.T) {
	s := NewStore()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	const delay = 4 * time.Millisecond
	var observed time.Duration
	tx.BindCommitControl(&CommitControl{
		Context: slowCommitContext{Context: t.Context(), delay: delay},
		Waited:  func(wait time.Duration, blocked bool) { observed = wait },
	})
	tx.StageTaskRow(17, TaskRow{Owner: 3, Status: TaskRowSuspended})
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if observed < delay {
		t.Fatalf("observed wait = %v, want at least %v", observed, delay)
	}
}
