package vm

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	checkpointHeapThreshold = 768 << 20
	checkpointHeapLogLimit  = 256 << 10
	checkpointHeapLogSlots  = 4
)

func observeCheckpointWorkerHeap(ctx context.Context) {
	dir := os.Getenv("BARN_CHECKPOINT_HEAP_LOGS")
	worker := flag.Lookup("test.fuzzworker")
	if dir == "" || runtime.GOOS != "linux" || worker == nil || worker.Value.String() != "true" {
		return
	}
	attempt := os.Getenv("BARN_CHECKPOINT_HEAP_ATTEMPT")
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				rss, err := checkpointWorkerAnonymousRSS()
				if err != nil {
					return
				}
				if rss >= checkpointHeapThreshold {
					captureCheckpointWorkerHeap(dir, attempt, rss, writeCheckpointWorkerHeap)
					return
				}
			}
		}
	}()
}

func checkpointWorkerAnonymousRSS() (uint64, error) {
	status, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, err
	}
	defer status.Close()
	return anonymousRSS(status)
}

func anonymousRSS(status io.Reader) (uint64, error) {
	scanner := bufio.NewScanner(status)
	for scanner.Scan() {
		key, value, _ := strings.Cut(scanner.Text(), ":")
		if key != "RssAnon" {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, errors.New("invalid RssAnon units")
		}
		kibibytes, err := strconv.ParseUint(fields[0], 10, 54)
		return kibibytes << 10, err
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("RssAnon unavailable")
}

func writeCheckpointWorkerHeap(out io.Writer) error {
	const (
		maxRecords = 32768
		maxStacks  = 16
		maxFrames  = 24
	)
	count, _ := runtime.MemProfile(nil, false)
	if count > maxRecords {
		return fmt.Errorf("heap profile has %d records, exceeding the %d-record capture limit", count, maxRecords)
	}
	profiles := make([]runtime.MemProfileRecord, min(count+64, maxRecords))
	count, ok := runtime.MemProfile(profiles, false)
	if !ok {
		return errors.New("heap profile record count grew during capture")
	}
	profiles = profiles[:count]
	slices.SortFunc(profiles, func(a, b runtime.MemProfileRecord) int {
		return cmp.Compare(b.InUseBytes(), a.InUseBytes())
	})
	if _, err := fmt.Fprintf(out, "sample_rate_bytes=%d live_profile_records=%d\n", runtime.MemProfileRate, count); err != nil {
		return err
	}
	for _, record := range profiles[:min(count, maxStacks)] {
		if _, err := fmt.Fprintf(out, "inuse_bytes=%d alloc_bytes=%d inuse_objects=%d\n", record.InUseBytes(), record.AllocBytes, record.InUseObjects()); err != nil {
			return err
		}
		frames := runtime.CallersFrames(record.Stack())
		for range maxFrames {
			frame, more := frames.Next()
			if _, err := fmt.Fprintf(out, "  %s %s:%d\n", frame.Function, frame.File, frame.Line); err != nil {
				return err
			}
			if !more {
				break
			}
		}
	}
	return nil
}

// An exclusive file creates one of four slots shared by all workers and retries
// in the job. Write identity before profiling so it survives a killed worker.
func captureCheckpointWorkerHeap(dir, attempt string, rss uint64, profile func(io.Writer) error) {
	for slot := 1; slot <= checkpointHeapLogSlots; slot++ {
		path := filepath.Join(dir, fmt.Sprintf("checkpoint-worker-heap-%d.log", slot))
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return
		}
		defer file.Close()
		if _, err := fmt.Fprintf(file, "pid=%d attempt=%q unix_time_ns=%d rss_anon_bytes=%d\n", os.Getpid(), attempt, time.Now().UnixNano(), rss); err != nil {
			return
		}
		writer := &checkpointHeapLogWriter{file: file, remaining: checkpointHeapLogLimit}
		err = profile(writer)
		switch {
		case writer.truncated:
			fmt.Fprintln(file, "\nheap capture truncated at 256 KiB")
		case err != nil:
			fmt.Fprintf(file, "\nheap capture error: %v\n", err)
		default:
			fmt.Fprintln(file, "\nheap capture complete")
		}
		return
	}
}

type checkpointHeapLogWriter struct {
	file      io.Writer
	remaining int
	truncated bool
}

func (w *checkpointHeapLogWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		w.truncated = true
		p = p[:w.remaining]
	}
	if len(p) == 0 && w.truncated {
		return 0, io.ErrShortWrite
	}
	n, err := w.file.Write(p)
	w.remaining -= n
	if err == nil && w.truncated {
		err = io.ErrShortWrite
	}
	return n, err
}

func TestCheckpointWorkerHeapCollector(t *testing.T) {
	rss, err := anonymousRSS(strings.NewReader("VmRSS:\t1234567 kB\nRssAnon:\t786432 kB\n"))
	if err != nil || rss != checkpointHeapThreshold {
		t.Fatalf("RssAnon = %d, error = %v", rss, err)
	}
	dir := t.TempDir()
	captureCheckpointWorkerHeap(dir, "1", rss, writeCheckpointWorkerHeap)
	calls := 0
	for i := 0; i < checkpointHeapLogSlots; i++ {
		captureCheckpointWorkerHeap(dir, "2", rss, func(out io.Writer) error {
			calls++
			_, err := io.WriteString(out, strings.Repeat("a", checkpointHeapLogLimit+1))
			return err
		})
	}
	if calls != checkpointHeapLogSlots-1 {
		t.Fatalf("profiles after first slot = %d, want %d", calls, checkpointHeapLogSlots-1)
	}
	first, err := os.ReadFile(filepath.Join(dir, "checkpoint-worker-heap-1.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `attempt="1"`) || !strings.Contains(string(first), "sample_rate_bytes=") || !strings.Contains(string(first), "heap capture complete") {
		t.Fatal("first capture did not retain worker metadata and a complete heap profile")
	}
	second, err := os.ReadFile(filepath.Join(dir, "checkpoint-worker-heap-2.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(second) > checkpointHeapLogLimit+256 || !strings.Contains(string(second), "heap capture truncated") {
		t.Fatal("second capture exceeded the limit or omitted its truncation marker")
	}
}
