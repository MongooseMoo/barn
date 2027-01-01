package engine

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast logs every change of a wizard bit and every set_verb_code()
// (execute.cc OP_PUT_PROP, verbs.cc bf_set_verb_code), and nothing when the
// bit keeps its value or the code does not compile.
func TestWizardBitAndVerbCodeChangesAreLogged(t *testing.T) {
	store := newConflictTestStore(t)
	admissionVerb(t, store, "change",
		`o = create(#0);`,
		`o.wizard = 0;`,
		`o.wizard = 1;`,
		`o.wizard = "still";`,
		`o.wizard = 0;`,
		`add_verb(o, {player, "rxd", "one two"}, {"this", "none", "this"});`,
		`set_verb_code(o, "two", {"return 1;"});`,
		`set_verb_code(o, "two", {"return 1"});`,
		`return o;`)
	rt := NewRuntime(store)
	defer rt.Stop()

	var object string
	records := captureRecords(t, func() {
		result, err := rt.RunServerVerbTask(0, "change", nil, 0)
		if err != nil || result.IsError() {
			t.Fatalf("change result = %+v, error = %v", result, err)
		}
		object = types.NewObj(result.Val.ID()).String()
	})
	name, _ := store.DirectTxn().ObjectName(0)
	want := []struct{ message, line string }{
		{"WIZARDED: " + object + " by programmer #0", "line 3:  Wizard bit set."},
		{"DEWIZARDED: " + object + " by programmer #0", "line 5:  Wizard bit unset."},
		{"CODE_CHANGE: " + name + " (#0) set verb " + object + ":one two", ""},
	}
	var got []map[string]any
	for _, record := range records {
		if message, _ := record["msg"].(string); strings.Contains(message, "WIZARDED") || strings.Contains(message, "CODE_CHANGE") {
			got = append(got, record)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("records = %v, want %d", got, len(want))
	}
	for i, w := range want {
		traceback, _ := got[i]["traceback"].(string)
		if got[i]["msg"] != w.message || !strings.Contains(traceback, w.line) {
			t.Errorf("record %d = %v, want %q with traceback line %q", i, got[i], w.message, w.line)
		}
	}
}
