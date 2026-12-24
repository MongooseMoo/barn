package main

import (
	"fmt"

	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Check the two IDs recorded by ToastWorld. An input fixture can have
// arbitrary tasks of its own, some of which finish during setup.
func checkWorld(path string) error {
	db, err := dbformat.LoadDatabaseReadOnly(path)
	if err != nil {
		return fmt.Errorf("load generated checkpoint: %w", err)
	}
	if db.Objects[0] == nil {
		return fmt.Errorf("missing setup marker object")
	}
	property, ok := db.Objects[0].Property("barn_world_setup")
	marker := property.Value
	if !ok || marker.Type() != types.TYPE_LIST || marker.Len() != 2 ||
		marker.Get(1).Type() != types.TYPE_INT || marker.Get(2).Type() != types.TYPE_INT {
		return fmt.Errorf("missing or invalid setup marker")
	}
	setup, delayed := marker.Get(1).Int(), marker.Get(2).Int()
	var queued, suspended int
	for _, fork := range db.QueuedTasks {
		if fork.ID == delayed {
			queued++
		}
	}
	for _, saved := range db.SuspendedTasks {
		s := saved.Snapshot
		if s.ID == setup && s.State == task.TaskSuspended && s.StartTime.Unix() >= task.IndefiniteSuspendStartTime.Unix() {
			suspended++
		}
	}
	if setup == delayed || queued != 1 || suspended != 1 {
		return fmt.Errorf("expected one queued fork %d and one suspended setup %d, found %d and %d", delayed, setup, queued, suspended)
	}
	return nil
}
