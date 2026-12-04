<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm the legacy clock record and fix loading of the next task section. | Evidence: V4 reported a queued-task count parse error before the fix. After it, zero and two clock records both preserved queued task 23 and its source.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify native two-parent integration and issue closure.

# Barn #1470 legacy database clocks

## Goal

Consume obsolete clock records in supported database versions before reading the queued-task section.

## State

Barn's v4, v5, and v17 loaders call readClocks. It consumes the header and ignores its declared record count. Pinned Toast `src/tasks.cc:2019–2032` reads the count, consumes one integer triple per clock, then reads queued tasks. Its writer emits zero clock records for compatibility. A search of tracked database fixtures found no positive-clock example.

## Decisions and why

Use an ordinary in-memory v4 fixture with legacy clock integer triples described by the reference reader. Keep ignored clock values outside retained database state.

The pre-fix v4 loader parsed the otherwise identical zero-clock fixture and failed the two-clock fixture with `read queued tasks: parse queued tasks count: input does not match format`. Both fixtures declare a real queued task with matching source after the clock section.

The reader now requires the clock count header and consumes one line containing three decimal integers per declared clock before entering the queued-task reader. Missing and wrong clock headers, negative counts, and incomplete or malformed records report their own section. No clock record is retained or allocated based on count.

## Next step

The two authored tests passed five repeats (`ok github.com/MongooseMoo/barn/db/format 1.296s`). Publish the independent pull request and track its hosted CI.
