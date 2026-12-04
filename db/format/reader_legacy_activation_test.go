package format

import (
	"bufio"
	"strings"
	"testing"
)

func TestReadDatabaseLegacyClockRecords(t *testing.T) {
	const header = "** LambdaMOO Database, Format Version 4 **\n0\n0\n0\n0\n"
	const tasks = "1 queued tasks\n0 1 100 23\n" +
		"0\n-111\n2 -7 -8 2 -9 2 88 -10 8\nNo\nMore\nParse\nInfos\ndisfunc\ndisfunc\n" +
		"0 variables\nreturn 1;\n.\n0 suspended tasks\n"
	for _, tc := range []struct{ name, clocks string }{
		{"zero", "0 clocks\n"},
		{"two", "2 clocks\n0 1 2\n3 4 5\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := parseDatabaseWithWaifIdentities(bufio.NewReader(strings.NewReader(header+tc.clocks+tasks)), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(db.QueuedTasks) != 1 || db.QueuedTasks[0].ID != 23 ||
				strings.Join(db.QueuedTasks[0].Code, "\n") != "return 1;" {
				t.Fatalf("queued tasks = %+v, want task 23 with its source", db.QueuedTasks)
			}
		})
	}
}

func TestReadLegacyClockSectionErrors(t *testing.T) {
	const header = "** LambdaMOO Database, Format Version 4 **\n0\n0\n0\n0\n"
	for _, tc := range []struct{ name, clocks, want string }{
		{"wrong header", "0 queued tasks\n", "read clocks: invalid clocks header"},
		{"negative count", "-1 clocks\n", "read clocks: invalid clocks count"},
		{"incomplete record", "2 clocks\n1 2 3\n", "read clocks: read clock 2"},
		{"malformed record", "1 clocks\n1 two 3\n", "read clocks: parse clock 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseDatabaseWithWaifIdentities(bufio.NewReader(strings.NewReader(header+tc.clocks)), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parse error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestReadQueuedTaskActivationV4(t *testing.T) {
	// LambdaCore-latest.db at MongooseMoo/lambdamoo-db-py commit
	// 15bdc121a7c4bfbaa45e1a5cc7d7ed92b427e345, blob
	// 261a7a73486c0fa83e503fed18e4ff026152d286: queued activation and
	// the following environment header. Managed Toast imports the LF dump.
	r := bufio.NewReader(strings.NewReader("0\n-111\n2 -7 -8 2 -9 2 88 -10 8\nNo\nMore\nParse\nInfos\ndisfunc\ndisfunc\n20 variables\n"))
	database := &Database{Version: 4}
	task := &QueuedTask{}
	if err := database.readQueuedTaskActivation(r, task); err != nil {
		t.Fatal(err)
	}
	if task.This != 2 || task.Player != 2 || task.Programmer != 2 || task.VerbLoc != 88 || task.Verb != "disfunc" {
		t.Fatalf("activation = %+v", task)
	}
	if next, err := readLine(r); err != nil || next != "20 variables" {
		t.Fatalf("next record = %q, %v; want environment header", next, err)
	}
}
