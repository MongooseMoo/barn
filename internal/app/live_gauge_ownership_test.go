package app

import (
	"encoding/json"
	"expvar"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	newServer := func() (*server.Server, func()) {
		srv, err := server.NewServerWithOptions(path, []listener.Spec{{Port: 1}}, 0, config.DefaultOptions())
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.LoadDatabase(); err != nil {
			t.Fatal(err)
		}
		stop := sync.OnceFunc(srv.Runtime().Stop)
		t.Cleanup(stop)
		return srv, stop
	}
	first, stopFirst := newServer()
	second, _ := newServer()
	second.Store().NoteCommitRetry()
	scrape := func(srv *server.Server, want float64) {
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
	scrape(first, 0)
	scrape(second, 1)
	stopFirst()
	second.Store().NoteCommitRetry()
	scrape(second, 2)
	if expvar.Get("barn.commit_retries") != nil {
		t.Error("the process expvar map retains a server-owned gauge")
	}
}
