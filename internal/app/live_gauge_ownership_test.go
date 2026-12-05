package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/server"
)

func TestDebugLiveGaugesBelongToTheirServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "world.db")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	db := dbstore.NewStore()
	if err := db.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := dbformat.NewWriter(file, db.Snapshot()).WriteDatabase(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	type instance struct {
		*server.Server
		scrape http.Handler
	}
	newServer := func() instance {
		srv, err := server.NewServerWithOptions(path, []listener.Spec{{Port: 1}}, 0, config.DefaultOptions())
		if err != nil {
			t.Fatal(err)
		}
		recorder := metrics.NewOperator("test", "test", srv.TaskCounts, srv.ConnectionCounts)
		srv.SetMetrics(recorder)
		return instance{srv, operatorMux(newLifecycle(), recorder.Handler())}
	}
	load := func(srv instance) func() {
		if err := srv.LoadDatabase(); err != nil {
			t.Fatal(err)
		}
		stop := sync.OnceFunc(srv.Runtime().Stop)
		t.Cleanup(stop)
		return stop
	}
	first, second := newServer(), newServer()
	stopFirst := load(first)
	scrape := func(srv instance, want any) {
		recorder := httptest.NewRecorder()
		debugMux(srv.Store, srv.DiagnosticGauges).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/debug/vars", nil))
		var values map[string]any
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET /debug/vars = %d", recorder.Code)
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &values); err != nil {
			t.Fatal(err)
		}
		if values["barn.commit_retries"] != want || values["memstats"] == nil {
			t.Errorf("commit retries = %v, want %v; memstats present = %v",
				values["barn.commit_retries"], want, values["memstats"] != nil)
		}
	}
	scrape(second, nil)
	load(second)
	second.Store().NoteCommitRetry()
	scrape(first, float64(0))
	scrape(second, float64(1))
	stopFirst()
	second.Store().NoteCommitRetry()
	scrape(second, float64(2))
	assertMetric := func(srv instance, sample string) {
		t.Helper()
		response := httptest.NewRecorder()
		srv.scrape.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), sample+"\n") {
			t.Fatalf("operator scrape status %d missing %q", response.Code, sample)
		}
	}
	out := second.Runtime().Eval(0, []string{"return 11;"})
	if out.Panic != nil || out.Result.Val.Int() != 11 {
		t.Fatalf("eval outcome = %+v", out)
	}
	assertMetric(first, `barn_tasks_started_total{kind="system"} 0`)
	assertMetric(second, `barn_tasks_started_total{kind="system"} 1`)
	assertMetric(second, `barn_tasks_completed_total{kind="system",outcome="ok"} 1`)
	for _, path := range []string{"/debug/vars", "/debug/pprof/", "/debug/loglevel"} {
		response := httptest.NewRecorder()
		second.scrape.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("operator served %s with %d", path, response.Code)
		}
	}
	response := httptest.NewRecorder()
	debugMux(second.Store, second.DiagnosticGauges).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("debug mux served /metrics with %d", response.Code)
	}
}
