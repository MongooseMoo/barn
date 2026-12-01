<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1484 | Evidence: TestFileWritesRaiseFlushErrors got success values 13 and 0 before the fix, then passed for both registered builtins.
- [ ] Verify PR checks, merge and closure if fixed in this campaign

# Barn #1484

## Goal

Confirm and disposition Barn #1484.

## State

In `builtins/fileio.go:675–678` and `:746–749`, the wizard-only write builtins can buffer a successful write, then discard the result of the flush required by mode `f`. `fflush` returns false when its write fails. These calls should raise E_FILE with the underlying error and filename, following the directly checked write above them. The public `file_writelines` path also uses `fileWriteLine` and already stops at the first error.

WSL Toast source `src/fileio.cc:703` and `:854` likewise discards fflush errors in the corresponding write paths. The regression checks a Barn error-reporting correction. No open PR was identified that edits these FileIO paths.

## Decisions

Return the existing file error from each flush-mode path. The regression uses a real pipe with a closed reader to trigger a failure after the data fits into the stdio buffer.

## Next step

Publish and watch the PR checks, then queue the verified head.
