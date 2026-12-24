<!-- codex-stop: 01a29c90-33cc-7e21-81ac-6682c0dd6424 -->
- [x] Verify the three reported inputs on managed Toast and reproduce on Barn. | Evidence: Toast reported lines 1, 3, 3. Barn reported 2, 4, 4.
- [x] Fix the diagnostic in the Barn worktree and check the same inputs. | Evidence: make conformance selected parser_try_except_finally.yaml plus admission, 6 passed.
- [ ] Publish the fix and regression, merge on green and verify issue closure.

## Goal
Resolve Barn #2414 so a try without a handler reports the line of endtry.

## State
The managed regression passed on Toast, failed on unchanged Barn and passed
on fixed Barn. Both servers used the suite's 2035-byte Test.db, SHA-256
1A3F23EBB549E02CCF5341668425118FCDC935B977096ADD87BC2A8EF29D408E.

## Decisions and why
parser/diagnostics.go:80 records the current token's position. In
parser/parser_stmt.go:568, check for a missing clause before consuming endtry
so the error points to the token that rules out a handler.

## Surprises
The suite and Barn have different Test.db files. Both runs use the suite fixture.

## Next step
Merge Barn on green before landing the suite change.
