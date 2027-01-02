package server

import (
	"slices"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
)

// Toast closes the connection of a player whose number is no longer valid once
// the task's slice is over, after everything the task sent.
func TestInvalidPlayerNumberClosesTheConnectionAfterTheSlice(t *testing.T) {
	for _, test := range []struct{ call, want string }{
		{"renumber(#20)", "{#1, {#20}}"},
		{"recycle(#20)", "{0, {#20}}"},
	} {
		t.Run(test.call, func(t *testing.T) {
			processor, cm, store := loginMessageSetup(t, nil)
			addTestObject(t, store, 20, dbstore.FlagUser)
			transport := newRecordingTransport("client")
			conn := cm.NewConnectionFromTransport(transport)
			t.Cleanup(conn.cancel)
			conn.SetListener(10, 7789, true)
			processor.loginPlayer(conn, 20, false)
			result := processor.runtime.Eval(2, []string{`notify(#20, "before"); r = ` + test.call + `; notify(#20, "after"); return {r, connected_players()};`}).Result
			if got := result.Val.String(); got != test.want {
				t.Fatalf("got %s, want %s", got, test.want)
			}
			if got := transport.writtenLines(); !slices.Equal(got, []string{"*** Connected ***", "before", "after", "*** Recycled ***"}) {
				t.Errorf("lines = %q", got)
			}
			if got := cm.ConnectedPlayers(true); len(got) != 0 {
				t.Errorf("still connected: %v", got)
			}
		})
	}
}
