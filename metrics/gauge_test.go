package metrics

import (
	"expvar"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

var gaugeTestSequence atomic.Uint64

func TestPublishGaugeReplacesAndSerializesReaders(t *testing.T) {
	name := "barn.test.gauge." + strconv.FormatUint(gaugeTestSequence.Add(1), 10)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range 32 {
		workers.Go(func() {
			<-start
			PublishGauge(name, func() int64 { return int64(i) })
			raw := expvar.Get(name).String()
			value, err := strconv.Atoi(raw)
			if err != nil || value < 0 || value >= 32 {
				t.Errorf("concurrent gauge read = %q, want an integer from 0 to 31", raw)
			}
		})
	}
	close(start)
	workers.Wait()

	published := expvar.Get(name)
	PublishGauge(name, func() int64 { return 101 })
	if got := published.String(); got != "101" {
		t.Fatalf("republished gauge = %s, want 101", got)
	}
	if got := expvar.Get(name); got != published {
		t.Fatal("republishing changed the registered expvar")
	}
}
