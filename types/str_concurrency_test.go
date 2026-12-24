package types

import (
	"fmt"
	"sync"
	"testing"
)

func TestConcurrentBothEndsOfSharedString(t *testing.T) {
	// Changing direction leaves free space at both ends.
	shared := NewStr("b").StrAppend(NewStr("c")).StrAppend(NewStr("d"))
	shared = NewStr("a").StrAppend(shared)
	original := shared.Str()
	const workers = 32
	var results [workers]Value
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Go(func() {
			part := NewStr(fmt.Sprintf("%02d", i))
			<-start
			shared.StrCharLen()
			if i%2 == 0 {
				results[i] = part.StrAppend(shared)
			} else {
				results[i] = shared.StrAppend(part)
			}
		})
	}
	close(start)
	wg.Wait()
	var reused [2]int
	for i, result := range results {
		part := fmt.Sprintf("%02d", i)
		want := part + "abcd"
		if i%2 != 0 {
			want = "abcd" + part
		}
		if got := result.Str(); got != want || result.StrCharLen() != len(want) {
			t.Fatalf("worker %d got %q, want %q", i, got, want)
		}
		if result.strRep().watermark == shared.strRep().watermark {
			reused[i%2]++
		}
	}
	if reused != [2]int{1, 1} || original != "abcd" || shared.Str() != "abcd" {
		t.Fatalf("claims %v, original %q, shared %q", reused, original, shared.Str())
	}
}

func TestConcurrentAppendFromSharedStringPreservesEachValue(t *testing.T) {
	const (
		workers = 32
		trials  = 100
		prefix  = "base!"
	)

	suffixes := make([]Value, workers)
	for worker := range suffixes {
		suffixes[worker] = NewStr(fmt.Sprintf("-%02d", worker))
	}

	for trial := range trials {
		shared := NewStr("ba").StrAppend(NewStr("se")).StrAppend(NewStr("!"))
		rep := shared.strRep()
		if rep.watermark == nil || cap(rep.data) < len(prefix)+suffixes[0].Len() {
			t.Fatal("shared string has no append frontier with spare capacity")
		}
		original := shared.Str()

		start := make(chan struct{})
		results := make([]Value, workers)
		var wg sync.WaitGroup
		for worker, suffix := range suffixes {
			wg.Go(func() {
				<-start
				if got := shared.Str(); got != prefix {
					t.Errorf("trial %d concurrent read = %q, want %q", trial, got, prefix)
				}
				results[worker] = shared.StrAppend(suffix)
			})
		}
		close(start)
		wg.Wait()

		if got := shared.Str(); got != prefix {
			t.Fatalf("trial %d shared string = %q, want %q", trial, got, prefix)
		}
		if original != prefix {
			t.Fatalf("trial %d string obtained before appends = %q, want %q", trial, original, prefix)
		}
		reused := 0
		for worker, result := range results {
			if got, want := result.Str(), prefix+suffixes[worker].Str(); got != want {
				t.Fatalf("trial %d worker %d appended string = %q, want %q", trial, worker, got, want)
			}
			if result.strRep().watermark == rep.watermark {
				reused++
			}
		}
		if reused != 1 {
			t.Fatalf("trial %d got %d results sharing the append frontier, want 1", trial, reused)
		}
	}
}
