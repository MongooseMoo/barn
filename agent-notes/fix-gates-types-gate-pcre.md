# Goal

Finish issues 1261, 1263 and 1297 and verify closure after merge.

## State

Constructor benchmark covers sizes zero through sixteen. Database retention, gate and regular expression workload measurements and race checks are outstanding.

## Decisions and why

Use independent PRs against master so each set of changes is verified on its own.

## Surprises

Gemini stopped before recording complete acceptance evidence.

## Next step

Run the issue workloads and follow the PR checks through merge.
