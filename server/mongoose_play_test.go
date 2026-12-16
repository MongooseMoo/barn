package server

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/command"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/types"
)

// Keep the checkpoint's listener requests out of the host network.
type playConnections struct{ *ConnectionManager }

func (playConnections) AddListener(listener.Spec) (listener.Descriptor, error) {
	return listener.Descriptor{}, errors.New("no listeners in offline play test")
}

// TestMongoosePlay runs the real connection worker against restored background
// tasks. Only use a disposable local copy and a private log directory.
func TestMongoosePlay(t *testing.T) {
	path := os.Getenv("BARN_PLAY_COPY")
	if path == "" {
		t.Skip("needs a disposable Mongoose copy")
	}
	opts, err := config.LoadFile("../profiles/barn/mongoose-outbound-off.conf")
	if err != nil || opts.OutboundNetwork {
		t.Fatalf("outbound-off profile required: %v", err)
	}
	opts.OutboundNetwork = false
	opts.ConflictCensus = os.Getenv("BARN_RUNTIME_DIAGNOSTICS") == "1"
	t.Chdir(t.TempDir())
	if catalog := os.Getenv("BARN_MONGOOSE_SOUND_DB"); catalog != "" {
		src, err := os.Open(catalog)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		if err := os.MkdirAll("files/sqlite", 0700); err != nil {
			t.Fatal(err)
		}
		dst, err := os.Create("files/sqlite/sound.sqlite")
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(dst, src)
		if err = errors.Join(err, dst.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if opts.ConflictCensus {
		f, err := os.OpenFile(filepath.Join(os.Getenv("BARN_PLAY_OUT"), "play.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		defer slog.SetDefault(slog.Default())
		slog.SetDefault(slog.New(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}
	s, err := NewServerWithOptions(path, listener.DefaultSpecs(7777), 0, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadDatabase(); err != nil {
		t.Fatal(err)
	}
	defer s.finishShutdown()
	defer s.cancel()
	host := s.runtime.Session().Host()
	host.ConnManager = playConnections{s.connManager}
	s.runtime.Session().ConfigureHost(host)
	const player = 2
	if os.Getenv("BARN_PLAY_STATS") == "off" {
		result := s.runtime.Eval(player, []string{"#9655.fire_stats_on = 0; return #9655.fire_stats_on;"})
		if result.CommandOutput() != "{1, 0}" {
			t.Fatalf("disable fire timing: %s", result.CommandOutput())
		}
	}
	s.callCheckpointedConnectionHooks()
	if err := s.callServerStarted(); err != nil {
		t.Fatal(err)
	}
	s.runtime.ReleaseStartupFinalization()
	s.input.Start()
	defer s.input.Stop()
	transport := newRecordingTransport("127.0.0.1")
	conn := s.connManager.NewConnectionFromTransport(transport)
	if err := s.connManager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	last, _ := s.store.DirectTxn().Location(player)
	var moves []types.ObjID
	t.Logf("start #%d", last)
	sample := func(d time.Duration) {
		for until := time.Now().Add(d); time.Now().Before(until); {
			time.Sleep(20 * time.Millisecond)
			loc, code := s.store.DirectTxn().Location(player)
			if loc != last {
				t.Logf("at %s location #%d code=%v", time.Since(start), loc, code)
				last = loc
				moves = append(moves, loc)
			}
		}
	}
	for i := range 30 {
		line := []string{";1+2", "look", "inventory", "@who", "exits"}[i%5]
		switch i {
		case 5, 20:
			line = "@go #66111"
		case 6, 21:
			line = "@go #4442"
		}
		now := time.Now()
		d := metrics.NewCommand(conn.ID, player, now, nil)
		t.Logf("at %s input %d %s", now.Sub(start), i+1, line)
		s.input.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: line, Diagnostic: d})
		sample(time.Second)
		if opts.ConflictCensus {
			tasks := s.runtime.UnfinishedTaskSummaries()
			for _, item := range tasks {
				if item.Verb != "@go" || item.This != player {
					continue
				}
				move := s.runtime.GetTask(item.ID)
				if move == nil {
					continue
				}
				now := time.Now()
				t.Logf("move %d %+v deadline=%v", item.ID, move.ReadinessSnapshot(), move.ReadyDeadline(now))
				stack := move.GetCallStack()
				for _, frame := range stack[max(0, len(stack)-3):] {
					t.Logf("frame #%d:%s@%d", frame.VerbLoc, frame.Verb, frame.LineNumber)
				}
				for _, candidate := range tasks {
					if child := s.runtime.GetTask(candidate.ID); child != nil && child.PendingReadier(now) == &move.State {
						t.Logf("blocked by %d #%d:%s %+v", candidate.ID, candidate.This, candidate.Verb, child.ReadinessSnapshot())
					}
				}
			}
		}
	}
	sample(5 * time.Second)
	if !slices.Equal(moves, []types.ObjID{66111, 4442, 66111, 4442}) {
		t.Errorf("movement sequence: %v", moves)
	}
	t.Logf("lines=%d attempts=%d conflicts=%d retry_waste=%+v", len(transport.writtenLines()), s.store.CommitAttempts(), s.store.CommitConflicts(), metrics.RuntimePhaseStats(metrics.RetryWaste))
	for _, line := range engine.FormatCommitGate(s.runtime.CommitGateReport(), 8) {
		t.Log(line)
	}
	for _, line := range engine.FormatConflictCensus(s.store.ConflictCensus(), int64(s.store.CommitSuccesses()), 8, opts.ConflictCensus) {
		t.Log(line)
	}
	const name = "BarnPlayRecycledThing"
	before := s.store.DirectTxn().MaxObject()
	s.input.EnqueueInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: "@create $thing named " + name})
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		if ids := s.store.ObjectIDsByNameSubstring(name, true); len(ids) == 1 {
			t.Logf("@create #%d previous max #%d", ids[0], before)
			if ids[0] > before {
				t.Error("created above the previous maximum")
			}
			return
		}
	}
	t.Error("@create did not produce the named object")
}
