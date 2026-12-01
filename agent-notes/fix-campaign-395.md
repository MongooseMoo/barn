<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Reconcile readiness and completion with the historical owner criteria | Evidence: #398, #471, and the shared SQLite completion caller.
- [x] Fix and test the narrow diagnostic gap | Evidence: five race-enabled focused passes.

# Barn issue 395

Trace ordinary SQLite completion and stale-generation diagnostics.

The last owner comment identifies ready-task batch blocking as fixed by #398 and asks for rejected-generation diagnostics specifically when a task is still suspended, plus a 16-player run with the old SQLite cache size. Merged #471 added aggregate AsyncRejected and diagnostic completion events, but they currently count every rejection without the suspension state. The current completion caller does not emit an unconditional warning for this case.

SQLite's query and other asynchronous builtins route through `runInBackground` after commit. The repair returns the outcome and task state under the existing completion lock and warns only when a rejected completion observed the task still suspended. The original boolean API and eligibility, ready timestamp, counters, and debug event retain their behavior. The warning adds task ID and generation without a query or result payload. A bounded fixture published an ordinary background effect, then exercised a replacement suspension and a killed task. The former warned without waking the task, and the latter remained quiet. Five race-enabled focused executions passed.

The public goodput series uses the current SQLite default of 256 MiB and does not establish the requested 16-player result at 2,000 KiB. Keep #395 open for that controlled cohort and the disposition of any warning found there. No real workload or private data was accessed.
