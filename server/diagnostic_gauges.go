package server

// diagnosticGauges contains runtime and store diagnostics owned by the server
// bound to the privileged listener.
var diagnosticGauges = map[string]func(*Server) int64{
	"barn.admission_active":         func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Active) },
	"barn.admission_queued":         func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Queued) },
	"barn.admission_service_ns":     func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Service) },
	"barn.admission_gate_wait_ns":   func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().GateWait) },
	"barn.admission_maintenance_ns": func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Maintenance) },
	"barn.admission_preempted":      func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Preempted) },
	"barn.admission_preemptions":    func(s *Server) int64 { return int64(s.Runtime().AdmissionStats().Preemptions) },
	"barn.commit_attempts":          func(s *Server) int64 { return int64(s.Store().CommitAttempts()) },
	"barn.commit_successes":         func(s *Server) int64 { return int64(s.Store().CommitSuccesses()) },
	"barn.commit_conflicts":         func(s *Server) int64 { return int64(s.Store().CommitConflicts()) },
	"barn.commit_retries":           func(s *Server) int64 { return int64(s.Store().CommitRetries()) },
	"barn.commit_escalations":       func(s *Server) int64 { return int64(s.Store().CommitEscalations()) },
	"barn.hot_read_renewals":        func(s *Server) int64 { n, _, _ := s.Store().HotReadStats(); return int64(n) },
	"barn.hot_read_refusals":        func(s *Server) int64 { _, n, _ := s.Store().HotReadStats(); return int64(n) },
	"barn.hot_read_declines":        func(s *Server) int64 { _, _, n := s.Store().HotReadStats(); return int64(n) },
}

// DiagnosticGauges returns the server-owned gauge names and their values.
// Before LoadDatabase, no server-owned observations are available.
func (s *Server) DiagnosticGauges() (values map[string]int64, loaded bool) {
	loaded = s.Runtime() != nil
	values = make(map[string]int64, len(diagnosticGauges))
	for name, read := range diagnosticGauges {
		if !loaded {
			values[name] = 0
			continue
		}
		values[name] = read(s)
	}
	return values, loaded
}
