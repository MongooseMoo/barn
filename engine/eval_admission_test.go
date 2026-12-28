package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/types"
)

// A player waits for the rest of an eval that suspended, as for the rest of a
// command. The work it forks is the player's, but nobody waits for it.
func TestSuspendedEvalTakesTurnsAsItsPlayer(t *testing.T) {
	const player, programmer = 7, 2
	eval := NewTaskFull(1, player, nil, 1000, 1)
	eval.IntrinsicEval, eval.Programmer = true, programmer
	if got, want := backgroundAdmissionKey(eval), (admission.Key{Principal: player, Class: admission.Background, Command: true}); got != want {
		t.Errorf("suspended eval: %+v, want %+v", got, want)
	}
	fork := NewTaskFull(2, player, nil, 1000, 1)
	fork.IntrinsicEval, fork.IsForked, fork.ForkInfo = true, true, &types.ForkInfo{Player: player}
	if got := backgroundAdmissionKey(fork); got.Command || got.Principal != player {
		t.Errorf("fork of an eval: %+v, want player %d and no command", got, player)
	}
}
