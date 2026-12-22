package types

import (
	"fmt"
	"sync"
	"testing"
)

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
