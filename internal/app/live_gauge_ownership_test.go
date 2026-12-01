package app

import (
	"encoding/json"
	"expvar"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/listener"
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
	newServer := func() *server.Server {
		srv, err := server.NewServerWithOptions(path, []listener.Spec{{Port: 1}}, 0, config.DefaultOptions())
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	load := func(srv *server.Server) func() {
		if err := srv.LoadDatabase(); err != nil {
			t.Fatal(err)
		}
		stop := sync.OnceFunc(srv.Runtime().Stop)
		t.Cleanup(stop)
		return stop
	}
	first, second := newServer(), newServer()
	stopFirst := load(first)
	global := expvar.Get("barn.commit_retries")
	if global == nil {
		t.Fatal("existing process gauge is missing")
	}
	if _, err := strconv.ParseInt(global.String(), 10, 64); err != nil {
		t.Fatalf("existing process gauge is not an integer: %v", err)
	}
	scrape := func(srv *server.Server, want any) {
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
}
