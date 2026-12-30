package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOnlyWholeCorrectPagesCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good":
			_, _ = fmt.Fprint(w, "the right text")
		case "/wrong":
			_, _ = fmt.Fprint(w, "something else")
		case "/error":
			http.Error(w, "the right text", http.StatusInternalServerError)
		case "/short":
			w.Header().Set("Content-Length", "100")
			_, _ = fmt.Fprint(w, "the right text")
		}
	}))
	defer server.Close()
	pages := []page{{"/good", 1, "right text"}, {"/wrong", 1, "right text"}, {"/error", 1, "right text"}, {"/short", 1, "right text"}}
	got := run(server.URL, pages, 2, 0, 200*time.Millisecond, time.Second)
	if got.OK == 0 || got.OK != got.Pages["/good"].OK {
		t.Fatalf("correct pages = %d, of them /good = %d", got.OK, got.Pages["/good"].OK)
	}
	for _, path := range []string{"/wrong", "/error", "/short"} {
		if row := got.Pages[path]; row.OK != 0 || row.Failed == 0 {
			t.Errorf("%s: ok=%d failed=%d, want only failures", path, row.OK, row.Failed)
		}
	}
}

func TestSummarizeCountsPagesFinishedInTheWindow(t *testing.T) {
	begin := time.Unix(100, 0)
	at := func(ms int) time.Time { return begin.Add(time.Duration(ms) * time.Millisecond) }
	samples := []sample{
		{started: at(-20), took: 10 * time.Millisecond},              // finished in the warm-up
		{started: at(-5), took: 10 * time.Millisecond},               // finished in the window
		{started: at(500), took: 30 * time.Millisecond},              // in the window
		{started: at(990), took: 20 * time.Millisecond},              // finished after it
		{started: at(990), took: 20 * time.Millisecond, err: "late"}, // a failure always counts
	}
	got := summarize([]page{{path: "/"}}, samples, 1, begin, time.Second)
	if got.OK != 2 || got.Failed != 1 || got.Goodput != 2 || got.P50 != 30 || got.Max != 30 {
		t.Fatalf("got %+v", got)
	}
}
