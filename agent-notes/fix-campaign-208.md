# Issue 208

## Goal

Reconcile the per-server metrics proposal with current endpoint and scheduler instrumentation.

## State

The reconciliation with #1569 keeps the listener-specific values and uses master's `ConnectionCount()` in the shared connection descriptor. This branch remains independent of #1558. When the two gauge changes meet, preserve the descriptor table for the HTTP listener and use that same table in #1558's weak-owner global publisher. Both branches define `publishGauges`, so the combined tree needs one implementation.

#207 delivered separate passive operator and privileged diagnostic muxes. The operator mux registers health and readiness only. There is no Prometheus dependency, private registry, or metrics route. The debug mux continues to expose the process-global expvar measures.

## Findings

- The reported server-ownership bug remains present in source. Server setup closes over its runtime when registering live gauges, and PublishGauge returns when a name is already registered. A later server therefore cannot bind its live gauges independently. Package-global counters aggregate both servers.
- Runtime diagnostics use a bounded phase enum and fixed wall-duration buckets, with no per-object or per-command metric labels. The run timeline separates admission wait, completion-to-dispatch queue wait, slice wall time and VM-attempt time. It is bounded diagnostic storage and does not provide a per-task run/queue/suspension histogram. A completion-to-dispatch clock is only a subset of eligible queue waits. Wake deadlines and indefinite suspension sentinels do not measure accumulated suspension time.
- Existing task started/killed/error/panic counters are not a mutually exclusive terminal outcome contract. Active and queued admission gauges are not the requested full task lifecycle census. Checkpoint and GC retain last duration in milliseconds and existing totals, without the proposed freshness timestamp, explicit categorical outcomes, or bucketed passive scrape contract. The current connections gauge uses connected-player enumeration.

## Disposition

Leave #208 open. The existing global ownership defect motivates the still-unimplemented per-server registry and cannot be verified as resolved by the delivered diagnostic clocks. No new telemetry, payload inspection, scrape rollout or production workload was used. A registry and new public contract require the requested engineering work, not a change to the first global callback.

## Scoped bug follow-up

Trace the existing debug listener's live gauge ownership and verify the stale callback with two ordinary in-process server instances.

The two-instance regression loaded separate runtimes from a disposable database, recorded one retry on the second store, and scraped the normal debug mux. The second endpoint reported zero instead of one, with process memstats present. Remove only per-instance live callbacks from global registration and retrieve them from the server bound to each debug listener. Preserve process-wide expvar and existing HTTP keys/units.

The endpoint gathers the owning server's gauges and snapshots the existing process expvar variables into an ordinary expvar.Map. The two-server regression checks both endpoints before and after stopping the first runtime, and confirms the per-instance gauges have no process-level registration. The existing load-race regression now covers /debug/vars. Both passed ten race repetitions (`ok github.com/MongooseMoo/barn/internal/app 2.722s`).

Open #1558 proposes a latest-server weak global fallback and independently serializes generic registration; a latest-server fallback would still give both concurrent listeners the same values. Open #1569 optimizes the same live-connection gauge. A combined landing should retain the scoped HTTP ownership, preserve #1558's generic registration work if it lands, and make the moved connection getter call #1569's ConnectionCount. No repository consumer uses expvar.Get for the moved server-level names; existing HTTP consumers keep their keys and types. Process-global counters and the broader Prometheus feature remain outside this fix.

## Integration follow-up

Keep process-global gauge registration and let #1558 own its weak replacement semantics. A shared server gauge definition table supplies process registration and listener serialization. Hide known server-owned names from an unloaded listener even when another loaded server has published them.

## Master merge (2026-12-03)

#1558 landed on master as `93442486` ("Make server gauges replaceable and non-retaining"): `server.go` gained the weak-owner `publishGauges`/`registerServerGauges` and `metrics.PublishGauge` now replaces a published gauge's reader. The merge conflicted in `LoadDatabase`, where this branch called its own `publishGauges` and master had moved the call to the end of the load. Resolution, as planned above: master's call site and weak-owner `publishGauges` stay; this branch's duplicate `publishGauges` is deleted from `diagnostic_gauges.go`; `registerServerGauges` now iterates the shared `diagnosticGauges` table, so process registration and the listener's `/debug/vars` read the same descriptors. go vet ./..., go build ./..., and go test for server, internal/app and metrics passed, plus the gauge tests under -race three times.
