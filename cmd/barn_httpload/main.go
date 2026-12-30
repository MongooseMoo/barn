// barn_httpload requests a fixed mix of pages from an HTTP server with a fixed
// number of clients and prints what came back as one line of JSON.
//
//	barn_httpload --url http://127.0.0.1:7780 --clients 16 --warmup 2s --measure 10s
//
// It is a closed loop: each client asks for its next page when the last one has
// arrived whole, over a new connection each time, as Mongoose's $httpd closes
// every connection. A page counts only when its status is 200, its body is as
// long as Content-Length says, and it contains the text that page must contain.
// Everything else is a failure. scripts/bench_httpd.py starts it.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/MongooseMoo/barn/internal/cli"
)

type page struct {
	path   string
	weight int
	want   string
}

// mix has the proportions of the requests mongoose.world got in the 23 hours to
// 2026-12-30 02:56 UTC, by the first part of the address: help 1891, changelog
// 1487, front page 381, display 275, robots.txt 149, another list 146. Requests
// that need a login (/mcp, /api) are left out.
var mix = []page{
	{"/help/", 21, "| Mongoose</title>"},
	{"/help/look", 623, "| Mongoose</title>"},
	{"/help/programming", 623, "| Mongoose</title>"},
	{"/help/rest?db=60", 624, "| Mongoose</title>"},
	{"/2667/", 100, "| Mongoose</title>"},
	{"/2667/rss", 80, "</rss>"},
	{"/2667/1843", 653, "| Mongoose</title>"},
	{"/2667/2122", 654, "| Mongoose</title>"},
	{"/", 381, "The world right now."},
	{"/display/33539", 275, "| Mongoose</title>"},
	{"/robots.txt", 149, "User-agent"},
	{"/768/", 146, "| Mongoose</title>"},
}

type sample struct {
	page    int
	started time.Time
	took    time.Duration
	bytes   int
	err     string
}

type pageResult struct {
	OK     int     `json:"ok"`
	Failed int     `json:"failed"`
	P50    float64 `json:"p50_ms"`
	P99    float64 `json:"p99_ms"`
	Bytes  int     `json:"bytes"`
}

type result struct {
	Clients  int                   `json:"clients"`
	Seconds  float64               `json:"seconds"`
	OK       int                   `json:"ok"`
	Failed   int                   `json:"failed"`
	Goodput  float64               `json:"goodput"`
	P50      float64               `json:"p50_ms"`
	P99      float64               `json:"p99_ms"`
	Max      float64               `json:"max_ms"`
	Pages    map[string]pageResult `json:"pages"`
	Failures map[string]int        `json:"failures"`
}

func fetch(client *http.Client, base string, p page) (int, error) {
	req, err := http.NewRequest(http.MethodGet, base+p.path, nil)
	if err != nil {
		return 0, err
	}
	// What Caddy sends on for a visitor (192.0.2.0/24 is for documentation).
	req.Host = "mongoose.world"
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	req.Header.Set("X-Forwarded-Host", "mongoose.world")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Accept", "text/html")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body) // fails when the body is shorter than Content-Length
	if err != nil {
		return len(body), err
	}
	if resp.StatusCode != http.StatusOK {
		return len(body), fmt.Errorf("status %d", resp.StatusCode)
	}
	if !bytes.Contains(body, []byte(p.want)) {
		return len(body), fmt.Errorf("body lacks %q", p.want)
	}
	return len(body), nil
}

// order repeats each page by its weight and shuffles them the same way in every
// run, so runs ask for the same pages in the same order.
func order(pages []page) []int {
	var out []int
	for i, p := range pages {
		for range p.weight {
			out = append(out, i)
		}
	}
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(out), func(a, b int) { out[a], out[b] = out[b], out[a] })
	return out
}

// quantile is the nearest-rank quantile of sorted, in milliseconds.
func quantile(sorted []time.Duration, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	at := min(len(sorted)-1, int(q*float64(len(sorted))))
	return float64(sorted[at]) / float64(time.Millisecond)
}

// summarize counts the pages that finished inside the window. A good page that
// finishes after it is left out; a failure after it still counts.
func summarize(pages []page, samples []sample, clients int, begin time.Time, window time.Duration) result {
	out := result{Clients: clients, Seconds: window.Seconds(), Pages: map[string]pageResult{}, Failures: map[string]int{}}
	perPage := make([][]time.Duration, len(pages))
	var all []time.Duration
	for _, s := range samples {
		finished := s.started.Add(s.took)
		if finished.Before(begin) || (finished.After(begin.Add(window)) && s.err == "") {
			continue
		}
		path := pages[s.page].path
		row := out.Pages[path]
		if s.err != "" {
			row.Failed++
			out.Failed++
			out.Failures[path+": "+s.err]++
		} else {
			row.OK++
			row.Bytes = s.bytes
			out.OK++
			perPage[s.page] = append(perPage[s.page], s.took)
			all = append(all, s.took)
		}
		out.Pages[path] = row
	}
	for i, took := range perPage {
		if len(took) > 0 {
			slices.Sort(took)
			row := out.Pages[pages[i].path]
			row.P50, row.P99 = quantile(took, 0.50), quantile(took, 0.99)
			out.Pages[pages[i].path] = row
		}
	}
	slices.Sort(all)
	out.Goodput = float64(out.OK) / window.Seconds()
	out.P50, out.P99, out.Max = quantile(all, 0.50), quantile(all, 0.99), quantile(all, 1)
	return out
}

func run(base string, pages []page, clients int, warmup, measure, timeout time.Duration) result {
	client := &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	turns := order(pages)
	begin := time.Now().Add(warmup)
	end := begin.Add(measure)
	found := make([][]sample, clients)
	var group sync.WaitGroup
	for c := range clients {
		group.Go(func() {
			// Clients start evenly spread over the same order.
			for at := c * len(turns) / clients; time.Now().Before(end); at++ {
				s := sample{page: turns[at%len(turns)], started: time.Now()}
				size, err := fetch(client, base, pages[s.page])
				s.took, s.bytes = time.Since(s.started), size
				if err != nil {
					s.err = err.Error()
				}
				found[c] = append(found[c], s)
			}
		})
	}
	group.Wait()
	return summarize(pages, slices.Concat(found...), clients, begin, measure)
}

func newRootCommand() *cobra.Command {
	root := cli.NewRoot("barn_httpload", "Request a fixed mix of Mongoose web pages and count the correct ones")
	root.Args = cobra.NoArgs
	base := root.Flags().String("url", "http://127.0.0.1:7780", "Server to ask")
	clients := root.Flags().Int("clients", 16, "Clients asking at once")
	warmup := root.Flags().Duration("warmup", 2*time.Second, "Time before counting starts")
	measure := root.Flags().Duration("measure", 10*time.Second, "Time counted")
	timeout := root.Flags().Duration("timeout", 30*time.Second, "Longest wait for one page")
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if *clients < 1 || *measure <= 0 {
			return fmt.Errorf("--clients and --measure must be positive")
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(run(*base, mix, *clients, *warmup, *measure, *timeout))
	}
	return root
}

func main() {
	os.Exit(cli.Execute(newRootCommand(), os.Args[1:], os.Stdout, os.Stderr))
}
