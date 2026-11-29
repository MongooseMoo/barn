# Goal

Finish issues 1261, 1263 and 1297 and verify closure after merge.

## State

PR #1358 is open. Mongoose retained 2,344,900 heap objects and 275,024,136 bytes. Seven differential PCRE workloads matched. Long ASCII measured 1.05x Toast and URL no-match 0.18x. A focused test covers admission when the packed reader count fills.

## Decisions and why

Use independent PRs against master so each set of changes is verified on its own.

## Surprises

Gemini stopped before recording complete acceptance evidence.

## Next step

Collect remaining benchmark, race and CI results and verify the closing links before merge.
