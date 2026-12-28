# Checkpoint publication and recovery

An ordinary checkpoint uses `database.new` and `database.new.waifids`.
An emergency checkpoint uses `database.new.PANIC` and
`database.new.PANIC.waifids`. The input database is never the publication target.
The portable database format and version-1 WAIF identity sidecar are unchanged.

Ordinary checkpoints register the store timestamp and copy the unversioned
anonymous state while admission is paused. Task and connection snapshots share
that boundary. Once admission resumes, the numbered-object walk and the WAIF
graph resolve at the registered timestamp. The writer owns the materialized
graph and releases the history registration before encoding or publishing
files. The capture interval still copies task and anonymous state. Shutdown
and panic checkpoints retain the terminal barrier through publication.

Two file renames cannot publish a pair atomically. Barn saves matching
generations before changing either output file. For output `database.new`,
publication creates:

- `database.new.recovery-<random>/next` and `next.waifids`;
- `previous` and `previous.waifids` in that directory when an output exists;
- `database.new.publication`, a small versioned recovery journal containing
  the recovery directory name and hashes of both files in each generation.

A previous portable database without a sidecar remains a supported generation.
The sidecar hash matters independently: two identical portable dumps can carry
different stable WAIF identities. Recovery validates both hashes and the sidecar
header before changing any output. It never accepts a mismatching sidecar.

Saved files use hard links when available; otherwise Barn copies and syncs them
with bounded memory. The publisher treats every saved inode as immutable.
The journal is published only after the saved pairs and journal file are ready.
The database and sidecar are then replaced separately. After publication is
synced, Barn removes and syncs the journal before deleting the saved generations.

## After a failed or interrupted publication

`LoadDatabase(output)` and the next checkpoint write recover a pending journal
automatically. Library callers can also call `format.RecoverCheckpoint(output)`;
pass the output name, including `.new` or `.new.PANIC`, rather than the input name.
From a script, run `barn recover-checkpoint --db database.new`. A service that
renames `database.new` to `database` before each start must run it before the
rename, because the journal names the original path. Move `database.new.waifids`
with the database, and remove an old `database.waifids` when there is none.

Recovery keeps a complete newly published pair. Otherwise it restores the
previous generation. If this was the first publication, it completes the saved
next generation. Recovery itself can be interrupted and retried: restoration
never moves away the only saved copy. A reported publication error can therefore
coexist with a usable newly published pair; callers must still handle the error.

If permissions or storage errors also prevent recovery, the error identifies
the saved directory and preserves both error causes. Keep the journal and saved
files together, resolve the filesystem problem, and retry loading or recovery.
Do not edit or truncate linked files, remove the pending journal, or delete its
saved directory. Invalid journals, missing saved files, or hash failures are
reported rather than silently bypassed. With no journal, ordinary strict
sidecar validation still applies.

A failed journal rename can leave an unreferenced recovery directory because
the filesystem may have changed even when the rename reported an error. A
failure after journal removal can also leave saved files. These leftovers are
deliberately retained; automatic recovery does not scan or delete unrelated
directories. Operators may remove a leftover only after establishing that no
pending journal references it and that the desired output pair loads correctly.

## Filesystem durability and ownership

On Unix, staged/copied files and the journal are synced. Barn syncs the saved
directory and its parent before journal publication, syncs the parent after
journal publication and output replacement, then syncs journal removal before
discarding backups. Filesystems must support file and directory `Sync`; errors
are returned. The protocol relies on those operations' filesystem guarantees.

On Windows, staged/copied files and the journal use file `Sync`; replacements
use `MoveFileExW` with `MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH`,
including extended paths. The package has no Unix-style directory sync on
Windows. Go documents that rename is not necessarily atomic on non-Unix
platforms, and Windows write-through moves are not a substitute for a verified
directory-fsync/power-loss guarantee. See [Go's rename contract](https://pkg.go.dev/os#Rename)
and [Microsoft's move flags](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw).

Fault injection and abrupt subprocess exits verify error handling and process
crash recovery on the tested platforms. They do not simulate hardware power
loss. Storage devices, network filesystems, and Windows directory durability
need platform-specific power-loss validation before stronger guarantees are made.

Loads, writes, and recovery of the same output path coordinate through an
adjacent `output.lock` file. A publisher or recovery operation owns the lock
exclusively. Readers hold a shared lock when the file exists. Ordinary and
emergency outputs have separate lock files. Keep the lock files in place so
all processes continue to open the same file.

Barn uses LockFileEx on Windows and flock on Darwin, DragonFly BSD, FreeBSD,
Linux, NetBSD, OpenBSD and Solaris. On other targets, the library can still
read a legacy database with no lock or pending journal. Checkpoint publication,
recovery and reads requiring a lock return an unsupported-operation error.

Other programs must use Barn's locking protocol to coordinate with active
operations. Use one spelling for the output path, and keep the containing
directory under the publisher's control. Saved files must stay immutable.

## Commit log

A checkpoint alone loses everything since the last one. With `COMMIT_LOG = 1`
Barn also saves every change to a log between checkpoints. It is off by default;
the settings are in the README's option table.

After a crash the world is every commit up to one moment and nothing after it.
Objects, WAIFs, anonymous objects and queued tasks come from the same moment.
Barn writes and syncs the log every `COMMIT_LOG_INTERVAL_MS`, so a crash
loses about that much and the time of one write. A task does not wait for the
log, and what it printed may be about a change that is lost.

### Files

The log is a directory of numbered SQLite files, by default the database path
with `.commitlog` added. Each checkpoint starts a new file. A file names the
checkpoint it follows by the SHA-256 digest of its database, and each group of
changes carries a checksum over itself and all before it. When a checkpoint is
published, the files it covers are deleted.

Barn writes a checkpoint at start-up before it runs any task or accepts any
connection, because the log needs one to follow. A final checkpoint at a clean
shutdown deletes the log.

### Starting

Start Barn the way it is always started: finish or restore the checkpoint, rename
it to the input name, start. Barn then applies the log, whether or not
`COMMIT_LOG` is still on. Do not move, rename or delete the log directory.
If Barn died while publishing a checkpoint, the log fits whichever of the two
checkpoints recovery keeps.

Barn refuses to start when

- the log is damaged before its end. `COMMIT_LOG_IGNORE_DAMAGE = 1` starts with
  the changes before the damage. Once its first checkpoint is published, the files
  are set aside as `.unused.sqlite`;
- the log follows a newer checkpoint than the input. Use that checkpoint. To go
  back to an older database on purpose, move the log directory away.

An unfinished group at the end is what a crash leaves behind, not damage.
A log that follows neither the input nor its `.new` is set aside with a warning.

### While running

If a write or sync fails, or a change is missing from the log, Barn logs an error,
stops saving changes and asks for a checkpoint. The checkpoint starts a new log.
It does not try the write again: after a failed sync the system may have dropped
the data. If that checkpoint fails too, Barn asks again every 30 seconds.

Barn warns when the oldest unsaved change is older than
`COMMIT_LOG_WARN_BEHIND_MS`. While a disk is slow, unsaved changes stay in memory.

After an upgrade, changes are saved again once the new process has written its
first checkpoint.

### What comes back differently

- A task that had started and not suspended is lost, as in a checkpoint. What it
  committed before a fork, suspension or outside call is kept.
- A task that was waiting for an outside call such as `curl()` continues with
  `E_INTRPT` from that call. The call is not made again.
- Suspended and forked tasks keep their start times. Tasks due in the same second
  can run in another order.
- `#0:user_disconnected` runs for the players who were connected.
- A value whose last use ended just before the crash can miss its `:recycle` call.
