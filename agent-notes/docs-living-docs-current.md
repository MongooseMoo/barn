# Living documentation matches the code

## Goal

Q: "Let's find more docs and iterate and bring them up to date?" Done means the
living docs match master: `docs/` outside its dated folders, the READMEs,
`AGENTS.md`, `CLAUDE.md`, and the help text they describe, committed on
`docs/living-docs-current`. Not included: a push or PR, and auditing the MOO
behaviour in `spec/` against Toast.

## State

Edited and committed on the branch; not pushed.

- `spec/go-design.md`: rewritten package map, task and concurrency, VM and
  database sections. It described a `scheduler` and a `kernel` package, one task
  at a time, and suspended tasks lost at checkpoint; none of that is true now.
- `spec/vm.md`, `spec/tasks.md`, `spec/database.md`: only the Barn
  implementation sections (removed types, the frame pool, the v3 frame marker,
  a `kill_task()` difference that no longer exists).
- `README.md`: table of every `--config` option, `moo-fuzz-source`, what
  `run-conformance.ps1` leaves out.
- `docs/wasm-builtins.md`: start commands that the CLI rejects, guest reuse.
- `docs/builtin-descriptors.md`: the full `barn-extensions` list.
- `docs/elle-isolation.md`, `tests/jepsen-checkpoint/README.md`: nightly
  extended runs, the missing controls, exit codes 6 and 7.
- `docs/parser-fuzzing.md`, `docs/execution-ownership.md`, the three profiling
  and gameplay guides, `CLAUDE.md`: smaller corrections.
- `make run` passed flags Barn rejects and no `serve`; fixed.

Checked: changed commands run against a build of this branch; README options
equal the keys in `config/parser.go`; documented Elle faults equal
`elleFaults` plus the two held read-only faults; line anchors land on the named
declarations.

## Decisions and why

- Dated records stay as written, `why-mongoose-slow.md` included: it calls
  itself a historical record.
- Links to `.tmp` recordings in the profiling guides stay: each guide says they
  are local evidence.
- Commands that ran scripts from the October `barn-gameplay-*` worktrees now use
  the main checkout. Their checkpoint file is gone, and the guides say so.
- `AGENTS.md` is rule text, so it was read and not changed.

## Surprises

- The nightly Elle runs of 2026-12-15 and 2026-12-16 are red because the healthy
  shard's evidence upload (about 1.1 GB) stalls. "Check histories" passed both times. Not changed here.
- `server/restart_held_task_semantics.yaml`, cited by the Jepsen README and
  `scripts/jepsen_checkpoint.py`, is only on an unmerged conformance branch.

## Next step

Push and open the PR when Q orders it.
