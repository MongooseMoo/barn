# Checkpoint publication and recovery

An ordinary checkpoint is written to `database.new`, an emergency checkpoint to
`database.new.PANIC`. The input database is never the publication target.

Ordinary checkpoints register the store timestamp and copy the unversioned
anonymous state while admission is paused. Task and connection snapshots share
that boundary. Once admission resumes, the numbered-object walk and the WAIF
graph resolve at the registered timestamp. The writer owns the materialized
graph and releases the history registration before encoding or publishing
files. The capture interval still copies task and anonymous state. Shutdown
and panic checkpoints retain the terminal barrier through publication.

Barn writes and syncs `database.tmp`, then renames it over `database.new`. The
rename is atomic, so `database.new` is always one whole checkpoint: the previous
one until the rename, the new one after it. A process that dies earlier can
leave `database.tmp` behind; the next checkpoint replaces it, and nothing loads it.

WAIFs that share a value in the world share it again after a load, because the
file writes each WAIF once and then refers to it. The identity Barn gives a WAIF
is not in the file. It is new after every load.

## After an interrupted checkpoint

Nothing has to be repaired. A service can rename `database.new` to `database`
and start.

### Files of an older Barn

An older Barn published a second file, `database.new.waifids`, with every
checkpoint, and kept a journal (`database.new.publication`) and saved copies
(`database.new.recovery-*`) while it replaced the two.

- Barn ignores a `.waifids` file and never writes one. Once this Barn has
  started, delete it. An older Barn refuses a database beside a `.waifids` file
  that does not match it, so delete it before going back to one.
- If the older Barn died while publishing, loading `database.new`, writing the
  next checkpoint, or `barn recover-checkpoint --db database.new` finishes the
  publication: the new checkpoint is installed from its saved copy. A
  service that renames `database.new` before each start must run
  `recover-checkpoint` before the rename, because the journal names the original
  path. Pass the output name, including `.new` or `.new.PANIC`.
- If a saved file is missing or damaged, or storage fails, the error names the
  saved directory. Keep the journal and the saved files together, fix the storage
  problem and retry. Recovery can itself be interrupted and repeated.

## Filesystem durability and ownership

On Unix, Barn syncs the staged file before the rename and the directory after it.
Filesystems must support file and directory `Sync`; errors are returned. An error
after the rename means that a power loss may still bring back the previous
checkpoint.

On Windows, the staged file uses file `Sync`; the replacement uses `MoveFileExW`
with `MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH`,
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
read a database with no lock or pending journal. Checkpoint publication,
recovery and reads requiring a lock return an unsupported-operation error.

Other programs must use Barn's locking protocol to coordinate with active
operations. Use one spelling for the output path, and keep the containing
directory under the publisher's control.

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
checkpoint it follows by the SHA-256 digest of its database, and holds the
identities of that checkpoint's WAIFs, by which later changes name them. Each group
of changes carries a checksum over itself and all before it. When a checkpoint is
published, the files it covers are deleted.

Barn writes a checkpoint at start-up before it runs any task or accepts any
connection, because the log needs one to follow. A final checkpoint at a clean
shutdown deletes the log.

### Starting

Start Barn the way it is always started: rename the checkpoint to the input
name, start. Barn then applies the log, whether or not
`COMMIT_LOG` is still on. Do not move, rename or delete the log directory.
If Barn died while publishing a checkpoint, the log fits whichever of the two
checkpoints is there.

Barn refuses to start when

- the log is damaged before its end. `COMMIT_LOG_IGNORE_DAMAGE = 1` starts with
  the changes before the damage. Once its first checkpoint is published, the files
  are set aside as `.unused.sqlite`;
- the log was written by a Barn whose log has another format. Start that Barn on
  this database once and shut it down cleanly, which saves everything in the
  database, then start the new one. `COMMIT_LOG_IGNORE_DAMAGE` does not change
  this. Removing the log loses what it holds;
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
