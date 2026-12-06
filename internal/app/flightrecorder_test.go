package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MongooseMoo/barn/internal/flightrecorder"
)

func TestFlightRecorderDebugRoute(t *testing.T) {
	mux := debugMux(nil, nil)
	request := httptest.NewRequest(http.MethodGet, "/debug/flightrecorder", nil)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("default-off route status = %d, want 404", response.Code)
	}
	recorder, err := flightrecorder.Start(flightrecorder.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recorder.Stop)
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.Len() == 0 {
		t.Fatalf("enabled route status = %d, body length = %d", response.Code, response.Body.Len())
	}
}
