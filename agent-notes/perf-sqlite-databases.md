<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Give independent SQLite databases independent validation, preserving alias, attachment, transaction and mixed-read dependencies. | Evidence: The engine interleavings, store renewal tests, hard link and path replacement cases and publisher attribution passed. A forked log insert and a zero-row prune leave the catalogue reader on attempt one. The reader of both databases and the aliased writer cases require attempt two.
- [ ] Verify native behavior and the Mongoose logger interleaving on a copied checkpoint, then publish and integrate after green isolation and conformance CI.

# Goal
Keep writes to log.sqlite from invalidating sound.sqlite reads, for all independent databases.

## State
The native regression on merged Barn repeated the reader for log inserts, empty log deletes, unrelated memory writes and a write beside an unused attachment. Each returned {2, {{0}}} instead of {1, {{0}}}. Those four now pass.
PR #2314 split private memory from file-backed invalidations. In cp-catprobe-16 the logger still cost 604473 discarded say ticks on 20 retries. The four sound SELECTs were all read-only.

## Decisions and why
Use real file identity for aliases. Keep observations alive across renewal and handle churn. Preserve the irreversible effect boundary and validate all observed databases.

## Surprises
The first checkpoint run eliminated logger retries but caught 45 say retries after a read-only PRAGMA table_info on the same handle. The generic PRAGMA rule also invalidated an unrelated attached file. Reproduced both cases and classified SQLite's table_info authorization as a table read. Other pragmas retain the existing checks.
Database handles can be renumbered when all close. ATTACH accepts computed expressions and bound filenames.
SQLite can omit the schema on a count(*) read. Metadata resolves candidate tables after the statement. Creating a table that shadows an unqualified name required a schema dependency even without a row dependency. That case failed on the intermediate build and now retries.

## Next step
Finish checkpoint captures, CI, isolation artifacts and integration.
