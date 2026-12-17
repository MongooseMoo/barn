# Elle nightly evidence upload

## Goal

The nightly extended Elle runs of 2026-12-15 and 2026-12-16 were red although
every history passed: `upload-artifact` gave up with "Upload progress stalled"
on the healthy shard's 1.1 GB archive. The upload has to be reliable without
dropping evidence.

## State

- `elle.yml` packs the evidence with `xz -2` instead of gzip.
- `scripts/check_elle.py` replaces each accepted healthy history with `.edn.xz`
  as soon as both checks are done, so the raw histories never pile up on disk.

The extended run dispatched on this branch proved the upload (24.7 MB in 3 s) and
found the second problem: it ran on the macmini guest, whose 18 GB disk filled
at seed 43 of 50, and the remaining Go builds failed with "No space left on
device". A second extended run checks the fix.

Measured on the healthy shard of the 2026-12-14 nightly run: 7.3 GB unpacked,
1.13 GB as gzip, 29 MB as `xz -2`, packed in 96 s in WSL; the extracted tree is
identical (`diff -r`).

## Decisions and why

- 50 `list-append.edn` files of about 154 MB are 99% of the archive. Each read
  repeats whole lists, farther apart than gzip's 32 KB window, so gzip leaves
  22 MB of each and xz 0.3 MB.
- `xz -2`, not the default: the same size, 1.5 s per history instead of 21 s.
- `xz` is on the workstation's WSL distribution and in the macmini guest. The
  PR's own run shows whether the GitHub-hosted image has it.

## Surprises

- The size was constant on passing nights too; only the stall was intermittent.
- The red nights of 2026-12-08 and 2026-12-09 had other causes: a runner lost
  contact, and the macmini guest's disk was full. The same 7.7 GB of raw
  histories is a likely cause of the second; its log was lost with the runner.
- PR 2324 left the merge queue once for the flaky conformance case
  `read_http_abrupt_close_while_pending`, fixed by suite PR 347 and Barn PR 2329.

## Next step

Read the second extended run. Queue the PR once PR 2329 is in.
