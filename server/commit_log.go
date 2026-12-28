package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/MongooseMoo/barn/db/commitlog"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// recoverChanges brings database up to the last change its commit log holds. A
// log is read whether or not COMMIT_LOG is still on. In an upgrade the running
// server has just saved everything.
func (s *Server) recoverChanges(database *dbformat.Database) error {
	if s.predecessor != nil {
		return nil
	}
	start := time.Now()
	recovered, err := commitlog.Recover(s.dbPath, s.options.CommitLog, database)
	if err != nil {
		return fmt.Errorf("recover from the commit log: %w", err)
	}
	s.damagedLog = recovered.Damaged
	if recovered.Groups != 0 || s.damagedLog != nil {
		s.saveAtStart = true
		slog.Info("changes since the checkpoint were recovered from the commit log",
			slog.Time("until", recovered.Until), slog.Int("groups", recovered.Groups),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	}
	return nil
}

// startCommitLog records every change to s.store from now on. Nothing is saved
// before the first checkpoint, which says what the log follows.
func (s *Server) startCommitLog() error {
	if !s.options.CommitLog.Enabled {
		return nil
	}
	s.saveAtStart = true
	log, err := commitlog.New(s.store, s.dbPath, s.options.CommitLog, func() { _ = s.requestCheckpoint() })
	if err != nil {
		return fmt.Errorf("start the commit log: %w", err)
	}
	s.commitLog = log
	if s.predecessor == nil {
		for i, conn := range s.checkpointedConns {
			s.recordCheckpointedConnection(i, conn, false)
		}
	}
	return nil
}

// recordCheckpointedConnection keeps a connection of the server before this one
// in the log until its #0:user_disconnected has run. No connection has an ID
// below 1.
func (s *Server) recordCheckpointedConnection(i int, conn dbformat.ActiveConnection, told bool) {
	s.store.RecordConnection(dbstore.ConnectionChange{ID: int64(-1 - i), Player: conn.Player, Listener: conn.Listener, Closed: told})
}

// saveFirst writes the checkpoint a new commit log follows.
func (s *Server) saveFirst() error {
	if !s.saveAtStart {
		return nil
	}
	s.saveAtStart = false
	start := time.Now()
	if err := s.dumpCheckpoint(s.beginOrdinaryCheckpoint, true, checkpointRunning); err != nil {
		return fmt.Errorf("write the checkpoint the commit log starts from: %w", err)
	}
	slog.Info("start-up checkpoint written", slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	return nil
}

// loggedCheckpoint is what binds a commit log file to a checkpoint.
type loggedCheckpoint interface {
	Digest() [sha256.Size]byte
	AnonymousIdentities() map[types.ObjID]types.ObjID
}

// publishLogged publishes a serialized checkpoint and says so in the log.
// rotation is the log file that starts where it was captured, or nil. If it has
// none the log is of no more use, because the checkpoint has everything.
func (s *Server) publishLogged(checkpoint checkpointStage, rotation *commitlog.Rotation) error {
	if rotation != nil {
		saved := checkpoint.(loggedCheckpoint)
		digest := saved.Digest()
		if err := s.commitLog.Bind(rotation, digest[:], saved.AnonymousIdentities()); err != nil {
			// A checkpoint without a log is worth more than neither.
			slog.Error("no commit log follows this checkpoint", slog.Any("err", err))
			rotation = nil
		}
	}
	if err := checkpoint.Publish(); err != nil {
		return err
	}
	err := commitlog.SetAside(s.dbPath, s.options.CommitLog, s.damagedLog)
	if err == nil {
		s.damagedLog = nil
	}
	if err != nil {
		// Do not delete them instead.
	} else if rotation != nil {
		err = s.commitLog.Published(rotation)
	} else if s.commitLog == nil {
		err = commitlog.Remove(s.dbPath, s.options.CommitLog)
	}
	if err != nil {
		slog.Warn("old commit log files could not be deleted", slog.Any("err", err))
	}
	return nil
}

// rotateLog starts a new log file for a checkpoint about to be captured. The
// caller holds the checkpoint barrier.
func (s *Server) rotateLog() (*commitlog.Rotation, error) {
	if s.commitLog == nil {
		return nil, nil
	}
	return s.commitLog.Rotate()
}

// stopCommitLog writes what is left and stops recording.
func (s *Server) stopCommitLog() {
	if s.commitLog == nil {
		return
	}
	if err := s.commitLog.Close(); err != nil {
		slog.Error("the commit log did not end well", slog.Any("err", err))
	}
}

// discardCommitLog stops the log after the final checkpoint, which has
// everything.
func (s *Server) discardCommitLog() {
	if err := errors.Join(s.commitLog.Close(), commitlog.Remove(s.dbPath, s.options.CommitLog)); err != nil {
		slog.Warn("the commit log could not be deleted; it will not be used", slog.Any("err", err))
	}
}
