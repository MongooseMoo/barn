package server

// DiagnosticGauges returns the live gauges owned by this server. Before
// loading there is no runtime from which to read them.
func (s *Server) DiagnosticGauges() map[string]int64 {
	runtime := s.Runtime()
	if runtime == nil {
		return nil
	}
	store := s.Store()
	admission := runtime.AdmissionStats()
	renewed, refused, declined := store.HotReadStats()
	return map[string]int64{
		"barn.tasks_live":               runtime.LiveTaskCount(),
		"barn.admission_active":         int64(admission.Active),
		"barn.admission_queued":         int64(admission.Queued),
		"barn.admission_service_ns":     int64(admission.Service),
		"barn.admission_gate_wait_ns":   int64(admission.GateWait),
		"barn.admission_maintenance_ns": int64(admission.Maintenance),
		"barn.admission_preempted":      int64(admission.Preempted),
		"barn.admission_preemptions":    int64(admission.Preemptions),
		"barn.connections_live":         int64(len(s.connManager.ConnectedPlayers(true))),
		"barn.commit_attempts":          int64(store.CommitAttempts()),
		"barn.commit_successes":         int64(store.CommitSuccesses()),
		"barn.commit_conflicts":         int64(store.CommitConflicts()),
		"barn.commit_retries":           int64(store.CommitRetries()),
		"barn.commit_escalations":       int64(store.CommitEscalations()),
		"barn.hot_read_renewals":        int64(renewed),
		"barn.hot_read_refusals":        int64(refused),
		"barn.hot_read_declines":        int64(declined),
	}
}
