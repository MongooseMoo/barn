package format

import (
	"log/slog"
	"os"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

const (
	repairBenchObjects = 50000
	repairBenchHubSize = 10000
)

// repairBenchDatabase builds a consistent 50k-object hierarchy: #1 is a hub
// parent of 10k objects and #2 a hub location holding the same 10k; every
// other object hangs off a parent and location chain of depth 3. With
// dropHubLinks, the hubs' children and contents lists start empty, so every
// hub member needs a top-down repair.
func repairBenchDatabase(dropHubLinks bool) *Database {
	database := &Database{Objects: make(map[types.ObjID]*store.ObjectBuilder, repairBenchObjects)}
	for id := types.ObjID(0); id < repairBenchObjects; id++ {
		obj := store.NewObjectBuilder(id)
		obj.SetLocation(types.ObjNothing)
		database.Objects[id] = obj
	}
	link := func(child, parent types.ObjID) {
		database.Objects[child].AppendParent(parent)
		database.Objects[parent].AppendChild(child)
	}
	move := func(what, where types.ObjID) {
		database.Objects[what].SetLocation(where)
		database.Objects[where].AppendContent(what)
	}
	for id := types.ObjID(3); id < repairBenchObjects; id++ {
		if id < 3+repairBenchHubSize {
			link(id, 1)
			move(id, 2)
			continue
		}
		link(id, 3+(id%97))
		move(id, 3+(id%89))
	}
	if dropHubLinks {
		database.Objects[1].SetChildren(nil)
		database.Objects[2].SetContents(nil)
	}
	return database
}

func BenchmarkRepairStartupIssuesConsistent(b *testing.B) {
	database := repairBenchDatabase(false)
	b.ReportAllocs()
	for b.Loop() {
		database.repairStartupIssues()
	}
	if len(database.startupRepairLogs) != 0 {
		b.Fatalf("consistent database logged %d repairs", len(database.startupRepairLogs))
	}
}

func BenchmarkRepairStartupIssuesHubRepairs(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		database := repairBenchDatabase(true)
		b.StartTimer()
		database.repairStartupIssues()
		if got := len(database.startupRepairLogs); got != 2*repairBenchHubSize {
			b.Fatalf("logged %d repairs, want %d", got, 2*repairBenchHubSize)
		}
	}
}

func BenchmarkRepairStartupIssuesFixture(b *testing.B) {
	path := os.Getenv("BARN_CHECKPOINT_DB")
	if path == "" {
		b.Skip("set BARN_CHECKPOINT_DB to a database path")
	}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	b.Cleanup(func() { slog.SetDefault(previous) })
	database, err := LoadDatabaseReadOnly(path)
	if err != nil {
		b.Fatalf("load %s: %v", path, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		database.startupRepairLogs = database.startupRepairLogs[:0]
		database.repairStartupIssues()
	}
	if len(database.startupRepairLogs) != 0 {
		b.Fatalf("repaired fixture logged %d repairs", len(database.startupRepairLogs))
	}
}
