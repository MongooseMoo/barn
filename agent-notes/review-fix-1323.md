# Barn #1323 review repair

## Goal

Preserve native filename and directory lookup behavior while listing under the rooted file directory.

## State

The review found that the rooted `io/fs` adapter rejects native Linux directory names outside UTF-8 and opens the result as a general file. The repair enumerates through a rooted directory handle and preserves sorted results. A normal Linux directory fixture covers the name encoding and ordering in PR CI.

The rooted mkdir API rejects non-permission bits that the legacy builtin's `os.Mkdir` call omitted during native mode conversion. The rooted call now receives the permission bits.

## Decisions and why

Open the directory as a path component so Go's rooted directory resolution applies, then enumerate the returned handle. Preserve the current missing-directory result.

## Surprises

The rooted `io/fs` interface and the rooted OS interface accept different path encodings. The rest of the file builtins already pass their native paths directly to the OS interface.

## Next step

Verify the required checks on the repaired PR head. SQLite remains an open follow-up under the original issue.
