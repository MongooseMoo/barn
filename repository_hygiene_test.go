package barn

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootRepositoryHygiene(t *testing.T) {
	// Root scratch belongs in the cleanup workflow, not in the index.
	scratchPatterns := []string{
		"notes-*.md", "*.exe~", "*.exe", "*.stackdump", "nul.#*",
		"test_*.txt", "tmp_*.txt", "toast_*.txt", "toast_*.err", "toast_*.out",
		"server_*.err", "server_*.out", "*.cpu", "*.mem", "*_results.txt",
		"*_look_*.txt", "check_*.txt", "create_test_*.txt", "*_trace.txt",
		"*.db.new", "*.waifids", "main.py", "hg.html", "compare.sh",
	}
	output, err := exec.Command("git", "ls-files", "-z", "--", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("list tracked files: %v\n%s", err, output)
	}
	for _, path := range strings.Split(string(output), "\x00") {
		if path == "" || strings.Contains(path, "/") {
			continue
		}
		for _, pattern := range scratchPatterns {
			if ok, _ := filepath.Match(pattern, strings.ToLower(path)); ok {
				t.Errorf("tracked root file %q matches scratch pattern %q; move it under notes/, experiments/, or delete it", path, pattern)
			}
		}
	}

	rootScratch := []string{
		"notes-anything.md",
		"nul.#7#",
		"bash.exe.stackdump",
		"probe.cpu",
		"test_probe.txt",
		"toast_probe.txt",
		"barn_look_probe.txt",
		"tmp_probe.txt",
		"probe.db",
		"test_probe.db",
		"probe.exe",
		"probe.log",
	}
	for _, path := range rootScratch {
		if output, err := exec.Command("git", "check-ignore", "--no-index", "-q", "--", path).CombinedOutput(); err != nil {
			t.Errorf("root scratch path %q is not ignored: %v\n%s", path, err, output)
		}
	}

	nestedScratch := []string{
		"nested/test_probe.txt",
		"nested/toast_probe.txt",
		"nested/barn_look_probe.txt",
		"nested/tmp_probe.txt",
		"nested/probe.db",
	}
	for _, path := range nestedScratch {
		err := exec.Command("git", "check-ignore", "--no-index", "-q", "--", path).Run()
		if err == nil {
			t.Errorf("root scratch ignore pattern unexpectedly matches %q", path)
			continue
		}
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != 1 {
			t.Fatalf("check nested scratch path %q: %v", path, err)
		}
	}

	protected := []string{
		"Test.db",
		"Test_conf.db",
		"Test_fresh.db",
		"Test_fresh2.db",
		"Test_full.db",
		"Test_waif.db",
		"toastcore.db",
		"argon2.dll",
		"sqlite3.dll",
		"pcre.dll",
		"nettle-8.dll",
		"libgcc_s_seh-1.dll",
		"libstdc++-6.dll",
		"libwinpthread-1.dll",
	}
	args := append([]string{"ls-files", "--error-unmatch", "--"}, protected...)
	if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("protected fixtures and runtime DLLs must remain tracked: %v\n%s", err, output)
	}
	for _, path := range protected {
		err := exec.Command("git", "check-ignore", "--no-index", "-q", "--", path).Run()
		if err == nil {
			t.Errorf("protected path %q is ignored", path)
			continue
		}
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != 1 {
			t.Fatalf("check protected path %q: %v", path, err)
		}
	}
}
