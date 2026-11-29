# Barn #1344 review repair

## Goal

Preserve reverse string search behavior and avoid rechecking every earlier prefix for a match near the end of multibyte text.

## State

`TestIndexRindexSearchPaths`, `TestStrtrTranslationPaths`, `TestStrsubCaseInsensitivePaths`, and `TestMatchUnusedGroupsShared` reported `PASS` with the reverse traversal. `git diff --check` exited 0.

## Decisions and why

Choose the nearer end of the subject to locate the first candidate boundary. Move backwards with UTF-8 reverse decoding and return the first matching start. Keep the existing first-byte filtering, character folding, malformed byte handling, and offset rules.

## Surprises

The PR's near-end benchmark uses a three-character needle and few matching prefixes. The new benchmark uses a multibyte subject with a long prefix shared by the earlier candidates, which would all be evaluated by the forward traversal.

Six controlled runs of all three builds measured 101.973 µs before the PR, 12,261.638 µs on the original PR, and 5.984 µs with the repair on the shared-prefix case. The existing multibyte no-match cases measured 30.74 and 43.91 µs after the repair, compared with 209.10 and 285.59 µs before the PR. All changed multibyte search cases allocated zero bytes per operation after the repair. Raw runs, timing controls, and benchstat output are in `C:/Users/Q/AppData/Local/Temp/barn-pr1344-rindex-review`.

## Next step

Verify the required checks on the repaired PR head.
