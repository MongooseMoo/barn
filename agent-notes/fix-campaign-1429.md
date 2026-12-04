<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm cross-process checkpoint ownership and read-only compatibility requirements. | Evidence: a separate writer and reader entered while a checkpoint was held on baseline Windows; the reader did not see the new WAIF identity.
- [x] Verify bounded two-process locking and draft the repair for publication. | Evidence: three final Windows runs passed, and Linux amd64 and macOS arm64 package builds exited 0.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1429

## Goal

Prevent separate processes from writing, recovering or reading through one checkpoint publication at the same time. Preserve optional no-mutation reads and independent ordinary and panic paths.

## State

Wave 25 cleared at 30 successful checks on each PR with only workstation Toast queued.

`checkpoint_stage.go:56-73` calls the in-process lock before recovery and deterministic temp creation. `RecoverCheckpoint` and `LoadDatabase` also enter that mutex. A distinct process can enter every one of those boundaries concurrently. `LoadDatabaseReadOnly` previously only coordinated with writers in its own process, and explicitly promises no filesystem changes. It opens the DB, then the sidecar validator hashes the database path separately, so a separate writer must be excluded during the whole read to preserve a coherent database/sidecar pair.

The adjacent lock file will stay in place to keep one lock identity across atomic publication. Writers and recovery use an exclusive OS lock. A reader opens an existing lock file using read-only access. If it is absent, the reader tries its legacy load and rechecks for a new lock before returning. When a first writer appeared during that attempt, the reader discards the tentative result, waits for the writer with a shared lock and reads again. A fresh read-only directory is unchanged.

Reviewed platform contracts for [Windows LockFileEx](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex) and [Unix flock](https://man7.org/linux/man-pages/man2/flock.2.html). The checkpoint writer and recovery entry points own locks once. The internal publish and recover helpers reuse that ownership. The #1430 peer uses the shared beginCheckpoint entry and avoids its acquisition line.

The final Windows test command returned `PASS` and `ok github.com/MongooseMoo/barn/db/format 30.729s` across three runs. It covered three separate child processes through these production entry points, preservation of a fresh directory, and journal removal only when recovery is requested. Separate Linux amd64 and macOS arm64 `go build ./db/format` commands exited 0. The package was executed on Windows only.

## Next step

Publish the independent branch for ordinary and conformance CI, including the pinned Elle workflow. Preserve its raw artifacts and confirm the issue closes after the queue merges the tested PR.

The campaign lead published PR #1592. Elle workflow run 46640025899 was queued on the original head. Exact-head synthetic merges against the adjacent #1588 and #1589 reader edits, separately and in one tree, exited 0. The final merged tree contains the shared-lock loader, the absent-versus-empty WAIF sidecar check, and the sized input buffer.

The checkpoint recovery docs identify library callers independent of the server. The initial PR head failed to build the format library on AIX and Plan 9 even though the base built there. The server itself is blocked there and on WebAssembly by build constraints in its existing libc dependency. The amended platform tags select the targets with `unix.Flock`. The fallback reports `errors.ErrUnsupported` when a real lock is needed and refuses mutation before creating any lock file. An untouched legacy database still loads. AIX has an x/sys binding for `FcntlFlock`, but [IBM's AIX documentation](https://www.ibm.com/docs/en/aix/7.2.0?topic=f-fcntl-dup-dup2-subroutine) describes process-associated locks that can be lost when a second descriptor for the same file is closed. The fallback keeps those semantics out of the checkpoint protocol.

Baseline and repaired format builds each recorded exit 0 on AIX ppc64, Plan 9 amd64, JS WebAssembly, WASI WebAssembly, Linux amd64 and Darwin arm64. Windows arm64 full command cross-build exited 0 before the tag-only platform changes. The repaired Windows amd64 process and journal regressions passed three runs (`PASS`, package 69.464s), and the JS WebAssembly runtime under Node passed read-only legacy loading and unsupported mutation checks (`PASS`, package 0.245s).
