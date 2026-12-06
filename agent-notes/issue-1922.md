# Issue #1922: connection_name_lookup holds exclusive commit gate across DNS

## Goal
Fix MongooseMoo/barn#1922: `connection_name_lookup(player, 1)` must not hold the
exclusive commit gate across a synchronous, untimed `net.LookupAddr`. Match
Toast-observable behaviour. PR, auto-merge, watch to merged.

## State
- Defect confirmed on master: builtins/network.go:1498-1504 calls
  beginIrreversible (exclusive commit gate) then cm.ConnectionNameLookup inline;
  server/connection_manager.go:988 calls net.LookupAddr(host) with no context.
- Toast (origin/master src/server.cc bf_name_lookup ~2930): always dispatches
  name_lookup_callback through background_thread(), rewrite or not. With thread
  mode off background_thread (background.cc ~217) runs the callback inline.
  The callback skips its result when shutdown_triggered. lookup_network_connection_name
  (network.cc ~1581) uses getaddrinfo + getnameinfo with no timeout of its own;
  on failure it returns the current name and status -1 (no rewrite).

## Decisions and why
- Use threadedCall/runInBackground exactly as curl() does: threaded, the lookup
  starts after the slice commits and releases the gate, and the task suspends;
  thread mode off, it runs inline behind beginIrreversible (Toast inline also
  blocks its single main thread).
- Thread the runtime context into ConnectionNameLookup and use
  net.DefaultResolver.LookupAddr(ctx, host): runtime shutdown cancels the
  lookup (Toast discards results on shutdown). Task kill does not cancel: in
  Toast the background callback runs to completion (and rewrites) even if the
  task is killed. No extra timeout: Toast has none beyond the OS resolver.

- Fix: builtins/network.go builtinConnectionNameLookup now builds a `lookup`
  closure and calls runInBackground when threadedCall(ctx); the inline path
  keeps beginIrreversible for rewrite. ConnectionManager.ConnectionNameLookup
  takes a context.Context; server/connection_manager.go uses
  net.DefaultResolver.LookupAddr(ctx, host). Stubs in builtins, engine tests and
  server/review_server_test.go updated to the new signature.
- Tests (builtins/booted_connection_test.go):
  TestThreadedConnectionNameLookupRunsOffTheCommitGate (blocking resolver; the
  call must return a suspension without crossing the gate, start only after
  FlushPendingEffects, resume with the name) and
  TestThreadedConnectionNameLookupCancelledByShutdown. Both red before the fix
  (first: "rewrite 0: connection_name_lookup ran the resolver inside the slice";
  second: panicked on the irreversible crossing), green after.

- Checked locally: gofmt -l (no output) and go vet ./builtins ./server ./engine
  exit 0; go test ./builtins ./server -count=1 ok; go test ./engine -run
  'Eval|Fork' ok; go test -race ./builtins -run ConnectionNameLookup ok.
- No new conformance test: the non-rewrite call now suspends like Toast's;
  existing suite cases (builtins/network_matrix.yaml connection_name_lookup(conn, 0),
  connection_name_lookup_call_shapes.yaml) already exercise it under thread
  mode, and the scheduling difference is only visible as interleaving.

## Surprises

## Next step
PR #1940 open on branch claude/issue-1922, auto-merge queued (merge queue sets
the method). Watch `gh pr checks 1940`; fix any red check on the branch; done
when GitHub shows #1940 merged.
