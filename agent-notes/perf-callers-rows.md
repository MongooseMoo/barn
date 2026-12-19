Plan: Q (2026-12-19): "fix the last caller's shit" — commit and land the callers() change left uncommitted after #2355.

- [x] Package gates on the change with `go test ./builtins ./types`; Done when both pass | Evidence: ok builtins 48.4s, ok types 8.0s on 2026-12-18 before the rebase
- [ ] Rebase on master and rerun `go test ./builtins ./types` plus `python scripts/bench_differ.py --corpus <callers lines> --repeats 5` against a master build; Done when tests pass, values match Toast and callers is faster than master
- [ ] Open the PR with `gh pr create --repo MongooseMoo/barn` and `gh pr merge --auto`; Done when it is queued with green checks

## Goal
callers() fills all row elements into one value array per call (types.AppendListRows over ActivationFrame.AppendRow), two allocations per call whatever the stack depth.

## State
Change was measured on 2026-12-18 at 474 ns (callers) and 626 ns (from a verb) net, versus 628 and 681 with #2355 alone.
