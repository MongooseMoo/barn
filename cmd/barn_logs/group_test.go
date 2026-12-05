package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/internal/cli"
)

func TestGroupedTracebackCommand(t *testing.T) {
	path := writeLog(t,
		`{"time":"2026-07-12T06:37:44Z","level":"ERROR","fingerprint":"ffffffffffffffff","error":"E_ARGS","traceback":"one"}`,
		`{"time":"2026-07-12T06:37:45Z","level":"ERROR","fingerprint":"aaaaaaaaaaaaaaaa","error":"E_TYPE","traceback":"later","player":9007199254740992}`,
		`{"time":"2026-07-12T00:37:43-06:00","level":"ERROR","fingerprint":"aaaaaaaaaaaaaaaa","error":"E_TYPE","traceback":"first\n(end)","frames":[{"player":9007199254740993}]}`,
		`{"time":"2026-07-12T06:37:46Z","level":"ERROR","fingerprint":"aaaaaaaaaaaaaaaa","error":"E_TYPE","traceback":"last","frames":[{"player":9007199254740992}]}`,
		`{"time":"2026-07-12T06:37:47Z","level":"INFO","fingerprint":"aaaaaaaaaaaaaaaa","error":"E_TYPE","traceback":"filtered","player":1}`,
		tracebackRecord,
	)
	run := func(extra ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		args := append([]string{"--dir", filepath.Dir(path), "--group", "--level", "error"}, extra...)
		status := cli.Execute(newRootCommand(), args, &out, &errOut)
		if status != 1 || errOut.Len() != 0 {
			t.Fatalf("status = %d, stderr = %q", status, errOut.String())
		}
		return out.String()
	}

	want := "aaaaaaaaaaaaaaaa  count=3 first=2026-07-12T00:37:43-06:00 last=2026-07-12T06:37:46Z distinct_players=2 error=E_TYPE\n" +
		"      first\n      (end)\n" +
		"ffffffffffffffff  count=1 first=2026-07-12T06:37:44Z last=2026-07-12T06:37:44Z distinct_players=0 error=E_ARGS\n" +
		"      one\n"
	if got := run(); got != want {
		t.Errorf("group report = %q, want %q", got, want)
	}

	var groups []tracebackGroup
	if err := json.Unmarshal([]byte(run("--json")), &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || groups[0] != (tracebackGroup{
		Fingerprint: "aaaaaaaaaaaaaaaa", Count: 3, DistinctPlayers: 2, Error: "E_TYPE",
		First: "2026-07-12T00:37:43-06:00", Last: "2026-07-12T06:37:46Z", Traceback: "first\n(end)",
	}) || groups[1].Fingerprint != "ffffffffffffffff" || groups[1].Count != 1 {
		t.Errorf("unexpected JSON groups: %+v", groups)
	}
	if got := run("--last", "1", "--json"); strings.TrimSpace(got) != "[]" {
		t.Errorf("last record predates fingerprints, grouped report = %q, want []", got)
	}
}
