Plan: "fix MongooseMoo/barn issue #1486 ... before Barn's v1.0.0 release. If nothing of the bug remains on master, add a regression test if none covers it and record the evidence in the note." (team-lead brief)
- [x] Read the issue, #1539 and #2095 with `gh issue view 1486` / `gh pr view`; Done when each part of the issue has a master status | Evidence: State section items 1-3
- [x] Read Toast source for the same path with `git -C C:/Users/Q/src/toaststunt show origin/master:src/network.cc`; Done when the Toast dial and lookup sites are cited | Evidence: network.cc:1086/1122/1124/1138, server.cc:2686/2947
- [x] Add the missing regression test, run `go test ./builtins -run TestOpenNetworkConnection -count=1`; Done when it passes and fails under mutation | Evidence: Verification section
- [x] Run `gofmt -l`, `go vet ./builtins`, `go test ./builtins -count=1`; Done when all clean | Evidence: gofmt empty, vet empty, test ok 52.5 s
- [x] Commit named paths with `git commit`; Done when `git status --short` shows no changes in builtins/runtime_options_test.go or the note | Evidence: commit "Pin open_network_connection dial outside the commit gate", status clean

# Release issue 1486

## Goal

Fix MongooseMoo/barn #1486 (open_network_connection negative timeout wraps; outbound dial and reverse DNS block the calling worker) before v1.0.0, or show nothing of it remains on master and pin it with a regression test.

## State

Checked against origin/master dcc15779 (worktree HEAD is the same commit).

1. Negative timeout wrap: fixed by #2095. builtins/connection.go:526-533 reads the option at full width; missing, non-integer and nonpositive values use 5 s, positive values cap at 300 s. Covered by builtins/runtime_options_test.go:112 (None, "30", 30, 0, -1, 300, 301, 2^32+1).
2. Reverse DNS in connection_name_lookup: fixed. builtins/network.go:1899-1900 runs the lookup through runInBackground when threaded, matching Toast server.cc:2947 (background_thread). The inline rewrite path crosses the irreversible boundary (network.go:1902-1907, #1539). Covered by builtins/booted_connection_test.go TestThreadedConnectionNameLookupRunsOffTheCommitGate, TestThreadedConnectionNameLookupCancelledByShutdown, TestConnectionNameLookupRewriteCrossesEffectBoundary.
3. open_network_connection dial: still synchronous in the calling task, as in Toast (network.cc:1086 getaddrinfo, 1122 set_timer(outbound_connect_timeout), 1124 connect, 1138 SSL_connect, all inside bf_open_network_connection with no background_thread; server.cc:2686). Toast blocks its whole server for the connect; Barn blocks only the calling task, and the dial is bounded (<=300 s) and cancelled by task kill and runtime shutdown (connection.go:474-484, #2095). The Barn-specific harm (holding the exclusive commit gate during the dial) does not occur: builtins/store_reads.go:46-54 routes open_network_connection through ExternalIO.BeginExternalIO, which commits the prefix and releases the gate before the dial (engine/split_io.go:22-45). No test pinned that open_network_connection takes this path; one is added now.

## Changes

- builtins/runtime_options_test.go: TestOpenNetworkConnectionDialsOffTheCommitGate. With a task that can checkpoint, the builtin must call BeginExternalIO("open_network_connection") before the dial and never cross the exclusive commit-gate hook.

## Verification

- New test passes. Mutation check: removing "open_network_connection" from the split-I/O list in store_reads.go:51 makes it fail ("external I/O boundaries = []", "commit gate crossings = 1"); list restored.
- gofmt -l on the changed file: clean. go vet ./builtins: clean. go test ./builtins -count=1: ok (52.5 s).

## Decisions and why

- No Barn production change: every part of the issue is either fixed on master or matches Toast's synchronous open_network_connection, which Barn already improves on (bounded, cancellable, off the commit gate). Moving the dial into runInBackground would change Toast-visible behaviour (task yield, and the helper reduces the {E_INVARG, "Connection failure", detail} raise to a bare code), as recorded in #2095's note.
- No conformance-suite change: no new behaviour discovery; #2095 already proved the timeout fixture on managed Toast and Barn.

## Surprises

None.

## Next step

Push and PR when ordered.

## PR draft

**Pin open_network_connection's dial outside the commit gate**

Adds a builtins test that open_network_connection, in a task that can checkpoint, commits its prefix through the split external-I/O boundary before dialling and never takes the exclusive commit gate. Removing the builtin from the split-I/O list makes the test fail. The other parts of #1486 were already fixed on master: the timeout is read at full width and bounded to 1-300 s with a 5 s default (#2095), dials are cancelled by task kill and shutdown (#2095), and connection_name_lookup runs its reverse DNS in the background as Toast does. The dial itself stays synchronous in the calling task, matching Toast's bf_open_network_connection.

Checked: go test ./builtins, go vet ./builtins, gofmt.

Fixes #1486
