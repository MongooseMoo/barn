//go:build opprofile

package engine

import (
	"fmt"
	"net/http"
	"os"
	"runtime/pprof"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/internal/flightrecorder"
	"github.com/MongooseMoo/barn/vm"
)

// startOpProfile records a Go CPU profile of one measured window whose samples
// name the running MOO instruction, and the programs those names refer to.
func startOpProfile(t *testing.T, prefix string, players int, registry *builtins.Registry) func() {
	t.Helper()
	if prefix == "" {
		return func() {}
	}
	prefix = fmt.Sprintf("%s-players%d", prefix, players)
	create := func(name string) *os.File {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	programs := create(prefix + ".programs.jsonl")
	finish := func() {
		vm.OpMode.Store(vm.OpOff)
		if err := vm.WriteOpPrograms(programs, registry); err != nil {
			t.Error(err)
		}
		if err := programs.Close(); err != nil {
			t.Error(err)
		}
	}
	vm.ResetOpCounts()
	if os.Getenv("BARN_MONGOOSE_OPCOUNT") == "1" {
		vm.OpMode.Store(vm.OpCount)
		return finish
	}
	vm.OpMode.Store(vm.OpLabel)
	cpu := create(prefix + ".cpu.pprof")
	started, stop, done := make(chan error), make(chan struct{}), make(chan struct{})
	// TrackCPUProfile makes slices label the work around the VM with their task.
	go flightrecorder.TrackCPUProfile(func(http.ResponseWriter, *http.Request) {
		defer close(done)
		started <- pprof.StartCPUProfile(cpu)
		<-stop
		pprof.StopCPUProfile()
	})(nil, nil)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	return func() {
		close(stop)
		<-done
		if err := cpu.Close(); err != nil {
			t.Error(err)
		}
		finish()
	}
}
