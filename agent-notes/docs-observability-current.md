# Observability documentation matches the code

## Goal

Q: "Please ensure the documentation on the metrics and that sort of thing are up
to date?" Every statement in the living docs about metrics, the debug and
operator HTTP endpoints, logs, tracing and profiling matches master, and what is
missing is added. Committed on `docs/observability-current`. A push or PR was
not ordered.

## State

Code read: `metrics/`, `server/diagnostic_gauges.go`, `internal/app/` endpoints
and heap watchdog, `engine/` diagnostics, timelines and replay,
`internal/flightrecorder`, `logging/`, `cmd/barn_logs`, `cmd/barn` flags.

Gaps found:

- `docs/operator-http.md` omits `/debug/commit-gate`, `/debug/task-timelines`,
  `/debug/flightrecorder` and `/debug/pprof/moo`, and has no list of the
  Prometheus series or the expvar names.
- `docs/workload-diagnostics.md`: no `shared_commit_gate` row in the phase table,
  no `projection` degrade path, and single-dash `barn_logs` flags.
- `README.md` calls `operator-http.md` "liveness and readiness probes" and lists
  no observability flags.
- `--operator-addr` help text does not mention metrics.
- `CLAUDE.md` omits the newer debug routes and `barn_logs` modes.

## Decisions and why

- Dated records (`experiments/`, `reports/`, `notes/`, `agent-notes/`) are
  history and stay as written; only living docs change.

## Surprises

None yet.

## Next step

Check the documented commands and names against real output, then edit.
