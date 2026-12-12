package flightrecorder

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCPUProfileTrackingKeepsActiveCapture(t *testing.T) {
	started := make(chan struct{})
	stop := make(chan struct{})
	done := make(chan struct{})
	long := TrackCPUProfile(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-stop
	})
	go func() {
		defer close(done)
		long(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/debug/pprof/profile", nil))
	}()
	<-started
	short := TrackCPUProfile(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "CPU profiling already in use", http.StatusInternalServerError)
	})
	short(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/debug/pprof/profile", nil))
	active := CPUProfileActive()
	close(stop)
	<-done
	if !active || CPUProfileActive() {
		t.Fatalf("capture tracking active after rejection = %v, after finish = %v", active, CPUProfileActive())
	}
}
