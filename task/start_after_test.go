package task

import (
	"math"
	"testing"
	"time"
)

// A MOO delay longer than a time.Duration holds (about 292 years) must still
// land that many seconds in the future, as Toast's double_to_start_tv adds it
// to now; converting it through time.Duration overflowed into the past.
func TestStartAfterBeyondDurationRange(t *testing.T) {
	now := time.Unix(1_800_000_000, 250_000_000)
	cases := []struct {
		seconds float64
		want    time.Time
	}{
		{1.5, now.Add(1500 * time.Millisecond)},
		{1e10, time.Unix(1_800_000_000+10_000_000_000, 250_000_000)},
		{1e10 + 0.5, time.Unix(1_800_000_000+10_000_000_000, 750_000_000)},
		{363410236465734, time.Unix(1_800_000_000+363410236465734, 250_000_000)},
		{5e18, time.Unix(1_800_000_000+5_000_000_000_000_000_000, 250_000_000)},
		// Toast's conversion and sum wrap, so these are ready at once.
		{1 << 63, time.Unix(1_800_000_000+math.MinInt64, 0)},
		{1e300, time.Unix(1_800_000_000+math.MinInt64, 0)},
		{math.Inf(1), time.Unix(1_800_000_000+math.MinInt64, 0)},
		{math.NaN(), time.Unix(1_800_000_000+math.MinInt64, 0)},
	}
	for _, c := range cases {
		if got := StartAfter(now, c.seconds); !got.Equal(c.want) {
			t.Errorf("StartAfter(now, %v) = %v, want %v", c.seconds, got, c.want)
		}
	}
}

func TestSuspendSecondsBeyondDurationRangeWakesInFarFuture(t *testing.T) {
	tk := NewState(1, 2, 100, 5)
	tk.SetState(TaskRunning)
	before := time.Now()
	tk.SuspendSeconds(1e10)
	if got := tk.WakeTime.Unix() - before.Unix(); got < 10_000_000_000 {
		t.Fatalf("suspend(1e10) wakes %d seconds after now, want at least 10000000000", got)
	}
}

// A delay whose end overflows Toast's time_t is over already.
func TestOverflowingSuspendIsReadyAtOnce(t *testing.T) {
	for _, seconds := range []float64{math.MaxInt64 - 1024, 1e19, math.Inf(1), math.NaN()} {
		if end := StartAfter(time.Now(), seconds); end.After(time.Now()) {
			t.Errorf("StartAfter(now, %v) = %v, want the past", seconds, end)
		}
	}
}
