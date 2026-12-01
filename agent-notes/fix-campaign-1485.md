<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1485 and record its disposition. | Evidence: A real SQLite insert after the row-ID read committed the stale attempt before the fix. Afterward the existing MVCC validator reported a single external conflict.
- [ ] Follow any fix through checks, merge, and issue closure.

# Investigate Barn issue 1485

`sqlite_last_insert_row_id` acquires the SQLite handle operation slot and reads connection-local state. `runInBackground` calls the read inline when thread mode is disabled or the task cannot suspend. Unlike `sqlite_query`, this branch did not record `ExternalWrites` for the optimistic attempt, and the descriptor did not establish a boundary. Capture the epoch while holding the same operation slot that serializes inserts and record it only on the inline optimistic transaction. The deferred threaded closure must never mutate the original transaction.

`go test ./builtins -run '^TestSqliteLastInsertRowIDValidatesExternalRead$' -count=1` reproduced `commit after another insert = E_NONE (validation failed false), want external conflict`. It passed after the inline path began capturing and recording the external epoch. The regression uses two real writes on the same in-memory SQL handle and checks the old row ID, the conflict kind, and that the read remains retryable.
