package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testGitHead = "0123456789abcdef0123456789abcdef01234567"

// helperLimit ends a pretend git that nothing killed or released. Tests wait for
// events, never for this, so it only has to outlast the slowest machine.
const helperLimit = time.Minute

// waitForFile reports whether path appeared within helperLimit.
func waitForFile(path string) bool {
	for deadline := time.Now().Add(helperLimit); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// The copied test executable supplies deterministic Git subprocess behavior.
// No shell, repository, server or external Git installation is involved.
func TestMain(m *testing.M) {
	if os.Getenv("BARN_TEST_GIT_METADATA") == "1" {
		if len(os.Args) > 1 && os.Args[1] == "metadata-pipe-child" {
			waitForFile(os.Getenv("BARN_TEST_GIT_PIPE_RELEASE"))
			if err := os.WriteFile(os.Getenv("BARN_TEST_GIT_PIPE_DONE"), nil, 0600); err != nil {
				os.Exit(90)
			}
			os.Exit(0)
		}
		if len(os.Args) > 1 && (os.Args[1] == "rev-parse" || os.Args[1] == "diff") {
			prefix := "BARN_TEST_GIT_DIFF"
			if os.Args[1] == "rev-parse" {
				prefix = "BARN_TEST_GIT_HEAD"
			}
			if started := os.Getenv(prefix + "_HANG"); started != "" {
				if err := os.WriteFile(started, nil, 0600); err != nil {
					os.Exit(92)
				}
				time.Sleep(helperLimit)
			}
			if os.Args[1] == "rev-parse" {
				fmt.Println(os.Getenv("BARN_TEST_GIT_HEAD_VALUE"))
				if os.Getenv("BARN_TEST_GIT_PIPE_DONE") != "" {
					child := exec.Command(os.Args[0], "metadata-pipe-child")
					child.Stdout, child.Stderr = os.Stdout, os.Stderr
					if err := child.Start(); err != nil {
						os.Exit(91)
					}
				}
			}
			code, _ := strconv.Atoi(os.Getenv(prefix + "_EXIT"))
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

func installMetadataGit(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	target, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		_ = source.Close()
		t.Fatal(err)
	}
	_, copyErr := io.Copy(target, source)
	sourceErr, targetErr := source.Close(), target.Close()
	if copyErr != nil || sourceErr != nil || targetErr != nil {
		t.Fatalf("copy helper: %v; close source: %v; close target: %v", copyErr, sourceErr, targetErr)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// This affects subsequently exec'd helper runtimes only: the current test
	// process has already initialized its race options. Keep all caller options
	// while removing the race runtime's default one-second helper exit delay.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	t.Setenv("BARN_TEST_GIT_METADATA", "1")
	t.Setenv("BARN_TEST_GIT_HEAD_VALUE", testGitHead)
	for _, name := range []string{"BARN_TEST_GIT_HEAD_EXIT", "BARN_TEST_GIT_DIFF_EXIT", "BARN_TEST_GIT_HEAD_HANG", "BARN_TEST_GIT_DIFF_HANG", "BARN_TEST_GIT_PIPE_RELEASE", "BARN_TEST_GIT_PIPE_DONE"} {
		t.Setenv(name, "")
	}
}

func TestGitImplementationRefClassifiesResults(t *testing.T) {
	for _, tc := range []struct {
		name, head, headExit, diffExit, want string
	}{
		{"clean", testGitHead, "0", "0", testGitHead + " tracked_dirty=false"},
		{"dirty", testGitHead, "0", "1", testGitHead + " tracked_dirty=true"},
		{"operational-error", testGitHead, "0", "128", testGitHead + " tracked_dirty=unknown"},
		{"head-failure", testGitHead, "128", "0", "unknown tracked_dirty=unknown"},
		{"invalid-head", "not-a-commit", "0", "0", "unknown tracked_dirty=unknown"},
		{"extra-head-line", testGitHead + "\nother", "0", "0", "unknown tracked_dirty=unknown"},
		{"sha256-head", strings.Repeat("a", 64), "0", "0", strings.Repeat("a", 64) + " tracked_dirty=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installMetadataGit(t)
			t.Setenv("BARN_TEST_GIT_HEAD_VALUE", tc.head)
			t.Setenv("BARN_TEST_GIT_HEAD_EXIT", tc.headExit)
			t.Setenv("BARN_TEST_GIT_DIFF_EXIT", tc.diffExit)
			ctx, cancel := context.WithTimeout(context.Background(), helperLimit)
			defer cancel()
			if got := gitRef(ctx); got != tc.want {
				t.Fatalf("implementation ref = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGitImplementationRefSharesDeadline(t *testing.T) {
	installMetadataGit(t)
	started := filepath.Join(t.TempDir(), "diff-started")
	t.Setenv("BARN_TEST_GIT_DIFF_HANG", started)
	ctx, cancel := context.WithTimeout(context.Background(), helperLimit)
	defer cancel()
	go func() {
		waitForFile(started)
		cancel()
	}()
	// HEAD was read before the budget ended; diff would run until it is killed.
	if got, want := gitRef(ctx), testGitHead+" tracked_dirty=unknown"; got != want {
		t.Errorf("implementation ref = %q, want %q", got, want)
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Errorf("context ended with %v, want it canceled once diff had started", ctx.Err())
	}
}

func TestGitImplementationRefHasABudget(t *testing.T) {
	installMetadataGit(t)
	t.Setenv("BARN_TEST_GIT_HEAD_HANG", filepath.Join(t.TempDir(), "head-started"))
	start := time.Now()
	if got := gitImplementationRef(); got != "unknown tracked_dirty=unknown" {
		t.Errorf("implementation ref = %q, want unavailable head after the budget", got)
	}
	// Without a budget the call lasts until the helper gives up by itself.
	if elapsed := time.Since(start); elapsed >= helperLimit {
		t.Errorf("a hanging git held the call for %v", elapsed)
	}
}

func TestGitImplementationRefBoundsInheritedPipe(t *testing.T) {
	installMetadataGit(t)
	dir := t.TempDir()
	release, done := filepath.Join(dir, "release"), filepath.Join(dir, "descendant-done")
	t.Setenv("BARN_TEST_GIT_PIPE_RELEASE", release)
	t.Setenv("BARN_TEST_GIT_PIPE_DONE", done)
	ctx, cancel := context.WithTimeout(context.Background(), helperLimit)
	defer cancel()
	got := gitRef(ctx)
	// The descendant holds git's output pipe until it is released below, so a
	// call that waited for the pipe would find the descendant finished.
	if _, err := os.Stat(done); err == nil {
		t.Error("the call lasted until the descendant closed the pipe")
	}
	if got != "unknown tracked_dirty=unknown" {
		t.Errorf("implementation ref = %q, want unavailable head after pipe timeout", got)
	}
	if ctx.Err() != nil {
		t.Errorf("the call ended with its context (%v), want the pipe wait bounded by itself", ctx.Err())
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !waitForFile(done) {
		t.Error("released pipe helper did not finish")
	}
}
