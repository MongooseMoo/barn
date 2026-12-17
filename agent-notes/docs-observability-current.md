# Observability documentation matches the code

## Goal

Q: "Please ensure the documentation on the metrics and that sort of thing are up
to date?" Every statement in the living docs about metrics, the debug and
operator HTTP endpoints, logs, tracing and profiling matches master, and what is
missing is added. Committed on `docs/observability-current`. A push or PR was
not ordered.

## State

Merged to master as PR 2317.

- `docs/operator-http.md`: added every Prometheus series, label value and
  bucket, every debug route and every expvar counter.
- `docs/workload-diagnostics.md`: fixed `barn_logs` commands whose single-dash
  flags exit 2, removed the nonexistent `barn -replay`, added the
  `shared_commit_gate` phase row and the `projection` path.
- `README.md`, `CLAUDE.md`, `spec/go-design.md` and the `--operator-addr` and
  `--debug-addr` help text now cover metrics, the newer routes and flags.
- `barn serve --replay-capture` crashed on every start: `internal/app/app.go`
  used the runtime before `LoadDatabase` created it. Fixed, with
  `TestRunReplayCaptureStartsWithLoadedRuntime`.
- The `barn-run-logs` skill in the main checkout's untracked `.claude/skills/`
  had the same broken flags and ten removed counters; edited in place.

Checked: the documented series, counters and phases equal the output of a live
server's `/metrics` and `/debug/vars`; `go test ./cmd/barn ./internal/app` passes.

## Decisions and why

- Dated records (`experiments/`, `reports/`, `notes/`, `agent-notes/`) are
  history and stay as written; only living docs changed.

## Surprises

- The task, connection, checkpoint, sweep and panic counters moved from expvar
  to `/metrics`. `scripts/mongoose_barn_diagnostics.py` still looks for
  `barn.gc_sweeps` and `barn.tasks_live` in `/debug/vars` and records them as
  unavailable. Not changed.

## Next step

None here. The wider documentation pass continues on `docs/living-docs-current`;
its note is `agent-notes/docs-living-docs-current.md`.
