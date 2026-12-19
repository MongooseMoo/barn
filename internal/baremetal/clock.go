//go:build tamago

package baremetal

import (
	"errors"
	"time"

	"github.com/usbarmory/tamago/board/qemu/microvm"
	"github.com/usbarmory/tamago/kvm/pvclock"
)

// setWallClock sets the system time, which TamaGo starts at the Unix epoch
// (under KVM, at kvmclock's time since boot). The KVM host wall clock is used
// when the board found kvmclock, and the CMOS real-time clock otherwise.
func setWallClock() (source string, err error) {
	if now := pvclock.Now(microvm.AMD64); !now.IsZero() {
		microvm.AMD64.SetTime(now.UnixNano())
		return "kvmclock", nil
	}
	// The RTC refuses a read while it updates its registers, which takes
	// under 2 ms once a second.
	for range 100 {
		now, err := microvm.RTC.Now()
		if err == nil {
			microvm.AMD64.SetTime(now.UnixNano())
			return "rtc", nil
		}
		time.Sleep(time.Millisecond)
	}
	return "", errors.New("CMOS real-time clock stayed in update")
}
