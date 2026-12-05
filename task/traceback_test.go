package task

import (
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestFormatTracebackJoinsStoredVerbNamesLazily(t *testing.T) {
	frame := types.ActivationFrame{
		This:            1,
		Verb:            "evaluate",
		StoredVerbNames: []string{"eval*-d", "evaluate"},
		VerbLoc:         2,
		LineNumber:      3,
	}

	traceback := FormatTraceback([]types.ActivationFrame{frame}, types.E_INVARG.Message())
	if got := traceback[0]; !strings.Contains(got, "#2:eval*-d evaluate, line 3") {
		t.Fatalf("traceback did not use joined stored verb names: %q", got)
	}
}

func TestFormatTracebackAnonymousVerbLocation(t *testing.T) {
	definition := dbstore.LoadedAnonymousIdentity(6)
	stack := []types.ActivationFrame{
		{This: definition, ThisValue: types.NewAnon(definition), VerbLoc: definition, Verb: "direct", LineNumber: 2},
		{This: definition + 1, ThisValue: types.NewAnon(definition + 1), VerbLoc: definition, Verb: "inherited", LineNumber: 3},
	}
	traceback := FormatTracebackString(stack, types.E_INVARG)
	want := "*anonymous*:inherited, line 3:  Invalid argument\n" +
		"... called from *anonymous*:direct (this == *anonymous*), line 2\n" +
		"(End of traceback)"
	if traceback != want {
		t.Fatalf("traceback = %q, want %q", traceback, want)
	}
}
