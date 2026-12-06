package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type TaskKind uint8

const (
	CommandTask TaskKind = iota
	ForkTask
	SystemTask
	RestoredTask
	taskKindCount
)

var taskKinds = [taskKindCount]string{"command", "fork", "system", "restored"}

type TaskOutcome uint8

const (
	TaskOK TaskOutcome = iota
	TaskMOOError
	TaskKilled
	TaskPanic
	TaskAborted
	taskOutcomeCount
)

var taskOutcomes = [taskOutcomeCount]string{"ok", "moo_error", "killed", "panic", "aborted"}

type Protocol uint8

const (
	TCP Protocol = iota
	TLS
	WebSocket
	SecureWebSocket
	protocolCount
)

var protocols = [protocolCount]string{"tcp", "tls", "ws", "wss"}

// TaskCounts contains live tasks and their mutually exclusive observed states.
type TaskCounts struct {
	Live, Queued, Suspended, Running int
}

// Operator owns one server's instruments and private scrape registry.
type Operator struct {
	registry       *prometheus.Registry
	started        [taskKindCount]prometheus.Counter
	completed      [taskKindCount][taskOutcomeCount]prometheus.Counter
	run            [taskKindCount][taskOutcomeCount]prometheus.Observer
	queue          [taskKindCount]prometheus.Observer
	accepted       [protocolCount]prometheus.Counter
	checkpoints    [2]prometheus.Counter
	checkpointTime prometheus.Observer
	checkpointLast prometheus.Gauge
	sweeps         [2]prometheus.Counter
	sweepTime      prometheus.Observer
	panics         prometheus.Counter
}

func NewOperator(version, revision string, tasks func() TaskCounts, connections func() (open, players int)) *Operator {
	registry := prometheus.NewRegistry()
	m := &Operator{registry: registry}
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "barn_build_info", Help: "Build identity of the Barn executable.",
		ConstLabels: prometheus.Labels{"version": version, "revision": revision},
	})
	build.Set(1)
	registry.MustRegister(build)

	started := m.counters("barn_tasks_started_total", "Tasks entering the runtime catalog.", "kind")
	completed := m.counters("barn_tasks_completed_total", "Tasks settled by terminal outcome.", "kind", "outcome")
	run := m.histograms("barn_task_run_duration_seconds", "Physical engine execution time accumulated by a settled task.", "kind", "outcome")
	queue := m.histograms("barn_task_queue_wait_duration_seconds", "Eligible time before dispatch, observed once per dispatched queue stint.", "kind")
	for kind, name := range taskKinds {
		m.started[kind] = started.WithLabelValues(name)
		m.queue[kind] = queue.WithLabelValues(name)
		for outcome, state := range taskOutcomes {
			m.completed[kind][outcome] = completed.WithLabelValues(name, state)
			m.run[kind][outcome] = run.WithLabelValues(name, state)
		}
	}
	registry.MustRegister(&liveCollector{
		tasks: tasks, connections: connections,
		taskDesc:       prometheus.NewDesc("barn_tasks", "Current tasks by lifecycle state; live is the total.", []string{"state"}, nil),
		connectionDesc: prometheus.NewDesc("barn_connections", "Current open inbound and outbound transport connections.", nil, nil),
		playersDesc:    prometheus.NewDesc("barn_connected_players", "Unique authenticated players with an open connection.", nil, nil),
	})
	accepted := m.counters("barn_connections_accepted_total", "Accepted inbound transport connections.", "protocol")
	for protocol, name := range protocols {
		m.accepted[protocol] = accepted.WithLabelValues(name)
	}
	checkpoints := m.counters("barn_checkpoints_total", "Completed checkpoint attempts, including failures.", "outcome")
	sweeps := m.counters("barn_gc_sweeps_total", "Completed anonymous-object GC sweep attempts.", "outcome")
	for i, result := range [...]string{"error", "ok"} {
		m.checkpoints[i] = checkpoints.WithLabelValues(result)
		m.sweeps[i] = sweeps.WithLabelValues(result)
	}
	m.checkpointTime = m.histograms("barn_checkpoint_duration_seconds", "Checkpoint staging through durable publication and cleanup.").WithLabelValues()
	m.sweepTime = m.histograms("barn_gc_sweep_duration_seconds", "Anonymous-object sweep duration after taking ownership of a batch.").WithLabelValues()
	m.checkpointLast = prometheus.NewGauge(prometheus.GaugeOpts{Name: "barn_checkpoint_last_success_timestamp_seconds", Help: "Unix time of the most recent successful durable checkpoint, or zero at startup."})
	m.panics = prometheus.NewCounter(prometheus.CounterOpts{Name: "barn_panics_recovered_total", Help: "Go panics recovered by the execution runtime."})
	registry.MustRegister(m.checkpointLast, m.panics)
	return m
}

type liveCollector struct {
	tasks                                 func() TaskCounts
	connections                           func() (int, int)
	taskDesc, connectionDesc, playersDesc *prometheus.Desc
}

func (c *liveCollector) Describe(out chan<- *prometheus.Desc) {
	out <- c.taskDesc
	out <- c.connectionDesc
	out <- c.playersDesc
}

func (c *liveCollector) Collect(out chan<- prometheus.Metric) {
	tasks := c.tasks()
	open, players := c.connections()
	out <- prometheus.MustNewConstMetric(c.taskDesc, prometheus.GaugeValue, float64(tasks.Live), "live")
	out <- prometheus.MustNewConstMetric(c.taskDesc, prometheus.GaugeValue, float64(tasks.Queued), "queued")
	out <- prometheus.MustNewConstMetric(c.taskDesc, prometheus.GaugeValue, float64(tasks.Suspended), "suspended")
	out <- prometheus.MustNewConstMetric(c.taskDesc, prometheus.GaugeValue, float64(tasks.Running), "running")
	out <- prometheus.MustNewConstMetric(c.connectionDesc, prometheus.GaugeValue, float64(open))
	out <- prometheus.MustNewConstMetric(c.playersDesc, prometheus.GaugeValue, float64(players))
}

func (m *Operator) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *Operator) counters(name, help string, labels ...string) *prometheus.CounterVec {
	v := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	m.registry.MustRegister(v)
	return v
}

func (m *Operator) histograms(name, help string, labels ...string) *prometheus.HistogramVec {
	// Cover the microsecond-to-second range of the runtime diagnostic timer
	// and retain longer checkpoint and maintenance samples in explicit buckets.
	v := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: name, Help: help, Buckets: []float64{.00001, .0001, .001, .005, .01, .05, .1, .5, 1, 5, 10, 60},
	}, labels)
	m.registry.MustRegister(v)
	return v
}

func (m *Operator) TaskStarted(kind TaskKind) { m.started[kind].Inc() }
func (m *Operator) TaskCompleted(kind TaskKind, outcome TaskOutcome, elapsed time.Duration) {
	m.completed[kind][outcome].Inc()
	m.run[kind][outcome].Observe(elapsed.Seconds())
}
func (m *Operator) TaskQueueWait(kind TaskKind, elapsed time.Duration) {
	m.queue[kind].Observe(elapsed.Seconds())
}
func (m *Operator) ConnectionAccepted(protocol Protocol) { m.accepted[protocol].Inc() }
func (m *Operator) PanicRecovered()                      { m.panics.Inc() }

func (m *Operator) CheckpointFinished(start, end time.Time, ok bool) {
	result := 0
	if ok {
		result = 1
		m.checkpointLast.Set(float64(end.Unix()))
	}
	m.checkpoints[result].Inc()
	m.checkpointTime.Observe(end.Sub(start).Seconds())
}

func (m *Operator) SweepFinished(elapsed time.Duration, ok bool) {
	result := 0
	if ok {
		result = 1
	}
	m.sweeps[result].Inc()
	m.sweepTime.Observe(elapsed.Seconds())
}
