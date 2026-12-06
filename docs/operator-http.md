# Operator and debug HTTP listeners

Barn exposes two independently configured HTTP listeners with different trust
boundaries:

* `--operator-addr` serves `/metrics` and the passive `GET`/`HEAD /livez` and
  `GET`/`HEAD /readyz` probes. Liveness says the application loop is running;
  readiness becomes true only after player listeners bind and
  `#0:server_started()` completes, and is withdrawn before shutdown.
* `--debug-addr` exclusively serves `/debug/vars`, `/debug/pprof/*`, the
  read-only `/debug/conflict-census` (the MVCC conflict census as JSON; set
  `CONFLICT_CENSUS = 1` in the config file for writer, read-site and cost
  detail, and for `EarlyDetection`: the ticks an abort at the first tick
  checkpoint after a hot read was superseded would have saved), and the mutating `/debug/loglevel` endpoint. These diagnostics can be expensive or
  sensitive and must not be exposed as a passive monitoring surface.

Both flags default to `127.0.0.1:0`, a loopback address with an ephemeral port.
Barn logs each actual bound address. Set either flag to `off` to disable that
listener. A fixed port or non-loopback bind is an explicit operator choice.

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
