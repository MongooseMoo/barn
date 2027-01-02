package server

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
)

// A task sees its own switch_player() at once, as in Toast, although the
// connection is switched when the task commits.
func TestSwitchPlayerIsVisibleInItsOwnTask(t *testing.T) {
	for _, test := range []struct {
		name, script string
		login        bool
		want         string
	}{
		{"another player", "switch_player(#20, #21); return {connected_players(), connected_seconds(#21), `connected_seconds(#20) ! ANY', `connection_name(#20) ! ANY', connection_name(#21) != \"\", #21 in queue_info() != 0, #20 in queue_info()};", true, "{{#21}, 0, E_INVARG, E_INVARG, 1, 1, 0}"},
		{"there and back", "switch_player(#20, #21); switch_player(#21, #20); return {connected_players(), `connected_seconds(#21) ! ANY', connected_seconds(#20)};", true, "{{#20}, E_INVARG, 0}"},
		{"boot after the switch", "switch_player(#20, #21); boot_player(#21); return {connected_players(), `connected_seconds(#21) ! ANY', `connected_seconds(#20) ! ANY'};", true, "{{}, E_INVARG, E_INVARG}"},
		{"not logged in", "before = connected_players(); switch_player(connected_players(1)[1], #21); return {before, connected_players(), connected_players(1)};", false, "{{}, {#21}, {#21}}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			processor, cm, store := loginMessageSetup(t, nil)
			addTestObject(t, store, 20, dbstore.FlagUser)
			addTestObject(t, store, 21, dbstore.FlagUser)
			conn := cm.NewConnectionFromTransport(newRecordingTransport("client"))
			t.Cleanup(conn.cancel)
			if test.login {
				processor.loginPlayer(conn, 20, false)
			}
			result := processor.runtime.Eval(2, []string{test.script}).Result
			if result.IsError() || result.Val.String() != test.want {
				t.Errorf("got %+v, want %s", result, test.want)
			}
		})
	}
}
