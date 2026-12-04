# Issue 400

## Goal

Verify the reported Mongoose gas task's E_MAXREC attribution and the available exact number-promoted compatibility receipts.

## State

The archived report contains five E_MAXREC stacks, 8–17 frames, rooted at the gas scheduler. The legacy message cannot retrospectively identify which execution budget fired. #409 had another gas event but no attribution; #401's archived cell comparison used strict arithmetic. No exact number-promoted Barn/Mongoose Toast gas-cell receipt was found.

Current `engine/traceback.go:61–71` reports the native reason and message when available. #1198 switched the seconds budget to thread user CPU on Linux and Windows, and #1366 supplies the task limits on the actual first execution or resume. These changes do not establish which resource the old gas runs hit. The terminal traceback still lacks the tick and seconds amounts requested by #400. The ordinary `runTaskSliceAdmitted` caller computes final-attempt ticks and total executed ticks before handing off its result; the task clock has already ended its VM entry before this call. Add those known amounts to the E_MAXREC record without changing timeout-hook selection or any MOO behavior.

## Verification

The updated E_MAXREC traceback records final attempt ticks, total slice ticks including retries, both budget limits, and the charged execution seconds with the underlying clock kind. The duration is omitted if the clock is unavailable. The test exercises the real task clock and checks distinct attempt/slice tick counts and the preexisting reason/message in the single record. Ten race-enabled repeats passed (`ok github.com/MongooseMoo/barn/engine 1.928s`, exit 0); diff and formatting checks passed.

## Next step

Publish the diagnostic as a partial outcome. The number-promoted per-cell comparison on the original fork context needs an authenticated existing receipt or a separately authorized healthy managed Mongoose oracle run. The strict 27-cell/90-cell data, stock managed budget tests, and the later unrelated promoted setup controls do not establish either engine's behavior on these exact gas forks.
