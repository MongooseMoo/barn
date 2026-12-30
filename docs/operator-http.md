# Operator and debug HTTP listeners

Barn exposes two independently configured HTTP listeners with different trust
boundaries:

* `--operator-addr` serves `/metrics` and the passive `GET`/`HEAD /livez` and
  `GET`/`HEAD /readyz` probes. Liveness says the application loop is running;
  readiness becomes true only after player listeners bind and
  `#0:server_started()` completes, and is withdrawn before shutdown.
* `--debug-addr` exclusively serves the `/debug/` routes listed
  [below](#debug-routes). These diagnostics can be expensive or sensitive, one
  of them changes the log level, and they must not be exposed as a passive
  monitoring surface.

Both flags default to `127.0.0.1:0`, a loopback address with an ephemeral port.
Barn logs each actual bound address (`debug endpoint listening` and `operator
endpoint listening`), and writes the debug listener's address to `debug.addr` in
the log directory. Set either flag to `off` to disable that listener. A fixed port or non-loopback bind is an explicit operator choice.

Neither listener provides TLS or authentication. Do not expose either directly
to the Internet. Keep them behind a trusted local or private network boundary,
or use an authenticated TLS reverse proxy. In particular, keep the debug
listener restricted to administrators even when the operator listener is made
available to a scraper or orchestrator.

## Prometheus scrape

For a scraper on the same machine, start Barn with `--operator-addr 127.0.0.1:9464`:

```yaml
scrape_configs:
  - job_name: barn
    static_configs:
      - targets: [127.0.0.1:9464]
```

### Series

Every `barn_` series is present from startup for each of its label values.
Durations are in seconds.

| Series | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `barn_build_info` | gauge | `version`, `revision` | Build identity of the executable |
| `barn_tasks` | gauge | `state` | Current tasks: `live` (the total), `queued`, `suspended`, `running` |
| `barn_tasks_started_total` | counter | `kind` | Tasks registered |
| `barn_tasks_completed_total` | counter | `kind`, `outcome` | Tasks settled |
| `barn_task_run_duration_seconds` | histogram | `kind`, `outcome` | Execution time a settled task accumulated |
| `barn_task_queue_wait_duration_seconds` | histogram | `kind` | Eligible time before each dispatch |
| `barn_connections` | gauge | none | Open inbound and outbound connections |
| `barn_connected_players` | gauge | none | Unique authenticated players with an open connection |
| `barn_connections_accepted_total` | counter | `protocol` | Inbound connections accepted |
| `barn_checkpoints_total` | counter | `outcome` | Checkpoint attempts, including failures |
| `barn_checkpoint_duration_seconds` | histogram | none | Duration of each checkpoint attempt |
| `barn_checkpoint_last_success_timestamp_seconds` | gauge | none | Unix time of the last successful checkpoint |
| `barn_gc_sweeps_total` | counter | `outcome` | Anonymous-object sweeps |
| `barn_gc_sweep_duration_seconds` | histogram | none | Duration of each sweep |
| `barn_panics_recovered_total` | counter | none | Go panics the execution runtime recovered; anything above zero is a Barn bug |

| Label | Values |
| --- | --- |
| `kind` | `command`, `fork`, `system` (server-initiated tasks and intrinsic eval), `restored` (loaded suspended from the database) |
| `outcome` on task series | `ok`, `moo_error`, `killed`, `panic`, `aborted` |
| `outcome` on checkpoint and sweep series | `ok`, `error` |
| `protocol` | `tcp`, `tls`, `ws`, `wss` |

The histograms share the bucket bounds 10 µs, 100 µs, 1 ms, 5 ms, 10 ms, 50 ms,
100 ms, 500 ms, 1 s, 5 s, 10 s and 60 s. The scrape also carries the Prometheus
Go client's standard `go_*` and `process_*` series.

### How to read them

Task starts count registrations. Completion records a single outcome after the
physical execution lease, if any, has ended. `run_duration` adds the active
lease intervals, including speculative retries and work inside the engine
slice. Operator queries should read it as elapsed engine time, not CPU time.
The queue histogram observes one dispatched stint from the runnable schedule
time to the start of its execution lease. A future fork deadline and explicit
MOO suspension are excluded. A resumed task contributes a fresh queue sample.
Unstarted cancellations contribute a terminal count and zero active time.

`barn_connections` counts open managed transports, including pre-login and
outbound connections. `barn_connected_players` counts unique authenticated
players with a live connection. TCP and TLS count the accepted socket, including
TLS setup before authentication. WebSocket protocols count successful upgrades.

Checkpoint duration covers staging, capture, publishing and cleanup, including
failed attempts. The success timestamp updates after the durable checkpoint
completes. Before the first success it stays at zero. For a server with
checkpointing disabled, omit checkpoint freshness alerts. GC duration starts
when deferred work is taken for processing. Deferrals before taking a batch
are excluded, while an interrupted sweep contributes an error outcome.

```promql
sum by (kind) (rate(barn_tasks_started_total[5m]))
sum by (outcome) (rate(barn_tasks_completed_total{outcome!="ok"}[5m]))
histogram_quantile(0.95, sum by (le, kind) (rate(barn_task_queue_wait_duration_seconds_bucket[5m])))
barn_tasks{state="running"}
(time() - barn_checkpoint_last_success_timestamp_seconds) and (barn_checkpoint_last_success_timestamp_seconds > 0)
```

Labels are limited to predefined task kinds, outcomes, lifecycle states and
listener protocols. The build series uses only executable version and revision.

## Debug routes

| Route | Serves |
| --- | --- |
| `/debug/vars` | The [expvar counters](#expvar-counters) as JSON |
| `/debug/pprof/` | Go's profile index: `heap`, `goroutine`, `allocs`, `block`, `mutex`, `goroutineleak`, `threadcreate`, plus `profile` (CPU), `trace`, `cmdline` and `symbol` |
| `/debug/pprof/moo?seconds=N` | A pprof profile whose stacks are MOO verbs, sampled for `N` seconds (default 30). Answers 409 while another MOO profile is running |
| `/debug/conflict-census` | The MVCC conflict census and process work counters, as JSON |
| `/debug/commit-gate` | Exclusive commit gate holds per holder and shared gate waits, as JSON |
| `/debug/pauses` | What stopped every task, for how long and where the time went, and which tasks kept a sweep from running, as JSON. [How to read it](workload-diagnostics.md#why-every-task-stopped) |
| `/debug/task-timelines` | Slice timelines of running tasks and recent slow ones, as JSON |
| `/debug/flightrecorder` | The retained Go execution trace. 404 unless the server runs with `--flight-recorder` |
| `/debug/loglevel` | The current log level; `POST` with `?level=debug` (or `info`, `warn`, `error`) changes it without a restart |

The census, gate, pause and timeline routes are read-only and answer 503 until the
database is loaded. `CONFLICT_CENSUS = 1` in the `--config` file turns on
tracking: without it the timelines are empty, and the census and gate reports
leave out their detail (writers, read sites, loss paths, wasted ticks, queue
depth). Tracking costs time and memory on every transaction, so
it is off by default. [workload-diagnostics.md](workload-diagnostics.md)
explains how to read each report.

### Expvar counters

Besides Go's standard `cmdline` and `memstats`, `/debug/vars` serves the names
below. All are cumulative since the server started unless marked as current.
The `admission`, `commit` and `hot_read` names appear once the database is
loaded.

| Name | Meaning |
| --- | --- |
| `barn.admission_active` | Current: execution reservations held |
| `barn.admission_queued` | Current: requests waiting for admission |
| `barn.admission_preempted` | Current: yielded segments waiting for readmission |
| `barn.admission_preemptions` | Times a running segment lent its reservation |
| `barn.admission_service_ns` | Execution time charged to principals |
| `barn.admission_gate_wait_ns` | Commit gate waits, kept out of the service time |
| `barn.admission_maintenance_ns` | Time spent in anonymous-object sweeps |
| `barn.commit_attempts` | Commits attempted |
| `barn.commit_successes` | Commits that published |
| `barn.commit_conflicts` | Commits that failed read-set validation |
| `barn.commit_retries` | Conflict retries by the engine |
| `barn.commit_escalations` | Grants of the exclusive commit gate, not counting checkpoint snapshots |
| `barn.hot_read_renewals` | Transactions moved to the current clock at a stale hot read |
| `barn.hot_read_refusals` | Renewals refused because an earlier read was stale too |
| `barn.hot_read_declines` | Renewals declined because the transaction had staged more than property values |
| `barn.async_started` | Threaded operations started |
| `barn.async_completed` | Threaded operations finished |
| `barn.async_completion_rejected` | Finished operations whose task could no longer be resumed |
| `barn.runtime_phases` | Count, total, maximum, ticks and duration buckets per [runtime phase](workload-diagnostics.md#runtime-phases-and-retry-costs) |
| `barn.replay_capture` | Captures (`captured`) and refusals by reason, with `--replay-capture`; empty until the first one |
| `barn.wasm_faults_recovered` | Faults recovered in WASM builtins |

Task, connection, checkpoint, sweep and recovered-panic counts are on the
operator listener's `/metrics`, not here.
