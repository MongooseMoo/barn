# Native suspended task with an unassigned local

One checkpoint written by the managed canonical WSL Toast server
(`/root/src/toaststunt/build-release/moo`, the source revision named in
profiles/toast/stock-wsl-testdb.json, binary SHA256
61dd1799d82f75e33cb9c42fe48bd1966199ad83fda2f6298e3a7f872cc613dd) from the
conformance suite's packaged Test.db (SHA256
1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e), using the
suite's `server/suspended_unassigned_local_checkpoint_restart.yaml::restored_suspended_task_omits_unassigned_local`
under the managed `moo-conformance` harness in the toast-first direction of
scripts/cross-engine-session.sh. The Barn restart command was wrapped to copy
the database it was given; this file is the checkpoint Toast wrote and Barn
booted from.

SHA256: 4abe52988c385a9a3fdd60d6d269580ef696da781268e9122fcd7396bf8dff49

The checkpoint holds one forked task suspended in `suspend(3600)`. Its
activation writes the local `never`, which the task never assigned, as type
code 6 (TYPE_NONE) with no value, and `assigned` as INT 2 (execute.cc
write_rt_env, db_io.cc dbio_write_var). After load, queued_tasks(1) must list
`assigned` and must not list `never` (execute.cc make_rt_var_map).

Only the test-owned public Test.db objects and producer code are present. No
Mongoose or ChatMUD database or player data is included.
