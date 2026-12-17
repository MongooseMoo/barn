# Gameplay diagnostics read the counters Barn publishes

## Goal

`scripts/mongoose_barn_diagnostics.py` looked for `barn.gc_sweeps` and
`barn.tasks_live` in `/debug/vars`. Barn moved both to `/metrics` on the operator
listener, so every capture recorded them as unavailable and still passed.

## State

Done. Each snapshot also saves `<label>-metrics.prom` from the operator endpoint,
and fails when `barn_tasks` or `barn_gc_sweeps_total` is missing. The two removed
names are gone from the `/debug/vars` availability list.

Checked: the unit tests, and one snapshot against Barn's own metrics handler
(`metrics.NewOperator`) and Go's expvar and pprof handlers served from a
throwaway program. A full gameplay run was not made.

## Decisions and why

- Missing series fail the capture: recording them as unavailable is what hid
  the move.

## Next step

Merge the PR.
