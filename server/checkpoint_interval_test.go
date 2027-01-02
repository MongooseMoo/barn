package server

import (
	"math"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// server.cc set_checkpoint_timer: $server_options.dump_interval is read each
// time the timer is set, and a value below a minute means an hour.
func TestCheckpointTimerFollowsDumpInterval(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 1, 0)
	define := func(object types.ObjID, name string, value types.Value) {
		if code := store.DirectTxn().DefineProperty(object, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	define(0, "server_options", types.NewObj(1))
	s := &Server{store: store, checkpointInterval: 90 * time.Second}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	check := func(want time.Duration) {
		t.Helper()
		if got := s.nextCheckpointInterval(); got != want {
			t.Errorf("interval = %v, want %v", got, want)
		}
		s.armCheckpointTimer(timer)
		due := time.Until(time.Unix(0, s.nextCheckpointNano.Load()))
		if want < 1000*time.Hour && (due > want || due < want-10*time.Second) {
			t.Errorf("due in %v, want %v", due, want)
		}
	}
	check(90 * time.Second)
	define(1, "dump_interval", types.NewInt(60))
	check(time.Minute)
	for value, want := range map[types.Value]time.Duration{
		types.NewInt(59):            time.Hour,
		types.NewInt(-5):            time.Hour,
		types.NewInt(math.MaxInt64): time.Hour,
		types.NewInt(7200):          2 * time.Hour,
		types.NewStr("60"):          90 * time.Second,
	} {
		if code := store.DirectTxn().SetPropertyValue(1, "dump_interval", value); code != types.E_NONE {
			t.Fatal(code)
		}
		check(want)
	}

	s.checkpointInterval = 0
	s.nextCheckpointNano.Store(0)
	s.armCheckpointTimer(timer)
	if s.nextCheckpointNano.Load() != 0 {
		t.Error("--checkpoint-interval 0 did not turn periodic checkpoints off")
	}
}
