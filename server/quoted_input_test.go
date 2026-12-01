package server

import (
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestQuotedInputToCommandAndWaitingReader(t *testing.T) {
	const quoted = `#$"hello quoted world`
	for _, test := range []struct {
		name       string
		disableOOB bool
		line       string
		want       string
	}{
		{name: "quoted with OOB enabled", line: quoted, want: "hello quoted world"},
		{name: "quoted OOB marker is ordinary text", line: `#$"#$#hello fixture`, want: `#$#hello fixture`},
		{name: "quoted with OOB disabled", disableOOB: true, line: quoted, want: quoted},
		{name: "unquoted", line: "hello regular world", want: "hello regular world"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, conn, store := loginTestSetup(t, []string{`return 0;`})
			const player = types.ObjID(2)
			if err := p.connManager.SwitchPlayer(types.ObjID(-conn.ID), player); err != nil {
				t.Fatal(err)
			}
			if ec := store.DirectTxn().DefineProperty(0, "seen_input", dbstore.NewProperty(types.NewStr(""), player, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			addTestVerb(store, conn.ListenerObject(), "do_command",
				`if (argstr == "await fixture") #0.seen_input = read();`,
				`else #0.seen_input = argstr; endif`,
				`return 1;`)
			if test.disableOOB {
				requireConnectionOptionEval(t, p.runtime, `set_connection_option(#2, "disable-oob", 1); return 1;`, "1")
			}
			deliver := func(line string) {
				p.processInput(command.InputEvent{ConnID: conn.ID, Player: player, Line: line})
			}
			check := func(route string, want string) {
				t.Helper()
				got, ec := store.DirectTxn().PropertyValue(0, "seen_input")
				if ec != types.E_NONE || !got.Equal(types.NewStr(want)) {
					t.Errorf("%s received %v (%v), want %q", route, got, ec, want)
				}
			}
			deliver(test.line)
			check("command", test.want)
			if ec := store.DirectTxn().SetPropertyValue(0, "seen_input", types.NewStr("")); ec != types.E_NONE {
				t.Fatal(ec)
			}
			deliver("await fixture")
			if n := countReadingTasks(p.runtime, player); n != 1 {
				t.Fatalf("waiting readers = %d, want 1", n)
			}
			deliver(test.line)
			if n := countReadingTasks(p.runtime, player); n != 0 {
				t.Errorf("waiting readers after input = %d, want 0", n)
			}
			check("reader", test.want)
		})
	}
}
