# Native suspended create/recreate/recycle fixture

`toast-suspended-object-builtin.db` (SHA256
1f9137836d83264523564fc0ff74060ae58c7676e434d20d42bc109d70f00152) is the same
file as moo-conformance-tests
`src/moo_conformance/_db/startup/ObjectContinuationCheckpoint.db`, which
`server/startup_object_continuation_checkpoint.yaml` boots. It was written by
the managed canonical WSL Toast server (`/root/src/toaststunt/build-release/moo`,
SHA256 61dd1799d82f75e33cb9c42fe48bd1966199ad83fda2f6298e3a7f872cc613dd,
the stock oracle of `profiles/toast/stock-wsl-testdb.json`) from the suite's
packaged Test.db (SHA256
1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e), in one
session of the managed `moo-conformance` harness with capability admission.
The server command was a wrapper that copied the database each boot started
from and then ran `moo {db} {db}.new -p {port}`; this file is the database the
session's `restart_server` step booted from, after `dump_database()`.

The producing step forked five tasks, each suspended by `suspend()` inside a
verb a builtin called and continues after, and one unrelated task:

| Task | Call | Suspended in | Toast builtin state on frame 1 |
|---|---|---|---|
| 1 | `create(#9)` | `#9:initialize` | `create`, pc 2, `bf_create data: oid = 14` |
| 2 | `recreate(#11, #9)` | `#9:initialize` | `recreate`, pc 2, `bf_create data: oid = 11` |
| 3 | `recycle(#12)` | `#10:recycle` | `recycle`, pc 2, `bf_recycle data: oid = 12, cont = 0` |
| 4 | `call_function("create", #9)` | `#9:initialize` | `call_function` (`bf_call_function data: fname = create`) then `bf_create data: oid = 15` |
| 5 | `call_function("recycle", #13)` | `#10:recycle` | `call_function` (`bf_call_function data: fname = recycle`) then `bf_recycle data: oid = 13, cont = 0` |
| 6 | `v = suspend();` | its fork | none |

`#0.oc_builtin_tasks` holds tasks 1-5's ids, `#0.oc_other_task` task 6's,
and `#0.oc_marks` is five `"hook entered"` strings. Toast boots this file and
passes the suite test (the unrelated task resumes; the builtin tasks are
killed without being resumed).
