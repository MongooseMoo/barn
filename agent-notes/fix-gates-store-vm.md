# Goal

Finish issues 1255 and 1260 and verify closure after merge.

## State

PR #1357 is open. Defined-property writes measured 17.41 ms and map-key reads/writes 133.40 ms. Both returned the same values as Toast. Begin/release measured 76.83 ns/op, 256 B/op and one allocation. The writing memo hit measured 143.9 ns/op with zero allocations. Pinned Elle and full race evidence are pending.

## Decisions and why

Use independent PRs against master so each set of changes is verified on its own.

## Surprises

Gemini stopped before recording complete acceptance evidence.

## Next step

Run the issue workloads and follow the PR checks through merge.
