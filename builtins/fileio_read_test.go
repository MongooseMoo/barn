package builtins

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestFileListPreservesNativeDirectoryNames(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux accepts native directory names that are not UTF-8")
	}
	t.Chdir(t.TempDir())
	name := "caf\xe9"
	dir := filepath.Join("files", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"second", "first"} {
		if err := os.WriteFile(filepath.Join(dir, entry), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := newTestExecution()
	ctx.IsWizard = true
	got := builtinFileList(ctx, []types.Value{types.NewStr(name)})
	if !got.IsNormal() || got.Val.Len() != 2 {
		t.Fatalf("file_list returned %+v, want the two entries", got)
	}
	// Toast lists in readdir order, which the filesystem chooses.
	names := []string{got.Val.Elements()[0].Str(), got.Val.Elements()[1].Str()}
	slices.Sort(names)
	if names[0] != "first" || names[1] != "second" {
		t.Fatalf("file_list returned %q, want first and second", names)
	}
}

// Toast's file_mkdir takes one argument and calls mkdir(path, 0777)
// (src/fileio.cc:1336), so the process umask decides the permissions.
func TestFileMkdirUsesModeLimitedByUmask(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"legacy", "files"} {
		if err := os.Mkdir(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	ctx := newTestExecution()
	ctx.IsWizard = true
	got := builtinFileMkdir(ctx, []types.Value{types.NewStr("new")})
	if !got.IsNormal() {
		t.Fatalf("file_mkdir returned %+v", got)
	}
	legacy, err := os.Stat("legacy")
	if err != nil {
		t.Fatal(err)
	}
	created, err := os.Stat(filepath.Join("files", "new"))
	if err != nil {
		t.Fatal(err)
	}
	if !created.IsDir() || created.Mode().Perm() != legacy.Mode().Perm() {
		t.Fatalf("created directory mode = %v, want %v", created.Mode(), legacy.Mode())
	}
}

func TestFileReadCapsAllocationAtBytesRemaining(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("files/small.txt", []byte("small file"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := newTestExecution()
	ctx.IsWizard = true
	opened := builtinFileOpen(ctx, []types.Value{types.NewStr("small.txt"), types.NewStr("r-tf")})
	if opened.IsError() {
		t.Fatalf("file_open returned %s", opened.Error)
	}
	t.Cleanup(func() { builtinFileClose(ctx, []types.Value{opened.Val}) })

	result := builtinFileRead(ctx, []types.Value{opened.Val, types.NewInt(math.MaxInt64)})
	if result.IsError() {
		t.Fatalf("file_read returned %s", result.Error)
	}
	if got, want := result.Val.Str(), "small file"; got != want {
		t.Fatalf("file_read returned %q, want %q", got, want)
	}
}

func TestFileReadRejectsResultAboveStringLimit(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create("files/large.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1024); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	ctx := newTestExecution()
	ctx.IsWizard = true
	ctx.ServerOptions = &task.PendingServerOptions{MaxStringConcat: 100}
	opened := builtinFileOpen(ctx, []types.Value{types.NewStr("large.txt"), types.NewStr("r-tf")})
	if opened.IsError() {
		t.Fatalf("file_open returned %s", opened.Error)
	}
	t.Cleanup(func() { builtinFileClose(ctx, []types.Value{opened.Val}) })

	result := builtinFileRead(ctx, []types.Value{opened.Val, types.NewInt(math.MaxInt64)})
	if !result.IsError() || result.Error != types.E_QUOTA {
		t.Fatalf("file_read = flow %v, error %s; want E_QUOTA", result.Flow, result.Error)
	}
}

func TestFileReadPipe(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if _, err := writer.WriteString("ABC"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.IsWizard = true
	ctx.ServerOptions = &task.PendingServerOptions{MaxStringConcat: 3}
	ctx.Session.runtime.files.handles[1] = &mooFileHandle{file: reader, mode: "r-tn"}
	result := builtinFileRead(ctx, []types.Value{types.NewInt(1), types.NewInt(math.MaxInt64)})
	if result.IsError() || result.Val.Str() != "ABC" {
		t.Fatalf("read pipe: flow %v, error %s, value %v", result.Flow, result.Error, result.Val)
	}
}

// Toast's fread waits for the whole count from a pipe, so a writer that
// pauses mid-record does not cut the read short. Stock Toast, reading a FIFO
// written "ab", pause, "cdef", pause, close: file_read(h, 4) "abcd",
// file_read(h, 2) "ef", then "End of file" with file_eof 1 (2026-11-28).
func TestFileReadPipeWaitsForTheWholeCount(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	go func() {
		defer writer.Close()
		for _, part := range []string{"ab", "cdef"} {
			if _, err := writer.WriteString(part); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	ctx := newTestExecution()
	ctx.IsWizard = true
	ctx.Session.runtime.files.handles[1] = &mooFileHandle{file: reader, mode: "r-tn"}
	handle := types.NewInt(1)
	requireFileString(t, builtinFileRead(ctx, []types.Value{handle, types.NewInt(4)}), "abcd")
	requireFileString(t, builtinFileRead(ctx, []types.Value{handle, types.NewInt(2)}), "ef")
	code, message, _ := fileErrorParts(t, builtinFileRead(ctx, []types.Value{handle, types.NewInt(2)}))
	if code != types.E_FILE || message != "End of file" {
		t.Fatalf("read after the writer closed raised {%s, %q}, want {E_FILE, \"End of file\"}", code, message)
	}
	requireFileInt(t, builtinFileEOF(ctx, []types.Value{handle}), 1)
}

func TestFileReadEncodedAndListQuotas(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	data := "~~\n" + strings.Repeat("x", 8192) + "\nneedle\r\nneedle\n"
	if err := os.WriteFile("files/data", []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	num := types.NewInt
	str := types.NewStr
	tests := []struct {
		name    string
		builtin BuiltinFunc
		args    []types.Value
		strings int
		lists   int
	}{
		{"encoded read", builtinFileRead, []types.Value{num(2)}, 5, 0},
		{"encoded readline", builtinFileReadline, nil, 8, 0},
		{"encoded readlines", builtinFileReadlines, []types.Value{num(1), num(1)}, 8, 0},
		{"long readlines", builtinFileReadlines, []types.Value{num(2), num(2)}, 32, 0},
		{"readlines list", builtinFileReadlines, []types.Value{num(3), num(4)}, 100, 60},
		{"long grep", builtinFileGrep, []types.Value{str("x")}, 16, 0},
		{"grep list", builtinFileGrep, []types.Value{str("needle"), num(1)}, 100, 110},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := newTestExecution()
			ctx.IsWizard = true
			ctx.ServerOptions = &task.PendingServerOptions{MaxStringConcat: test.strings, MaxListValueBytes: test.lists}
			opened := builtinFileOpen(ctx, []types.Value{str("data"), str("r-bn")})
			if opened.IsError() {
				t.Fatal(opened.Error)
			}
			defer builtinFileClose(ctx, []types.Value{opened.Val})
			got := test.builtin(ctx, append([]types.Value{opened.Val}, test.args...))
			if got.Error != types.E_QUOTA {
				t.Fatalf("flow %v, error %s, want E_QUOTA", got.Flow, got.Error)
			}
		})
	}
}

func TestFileGrepSkipsLongNonmatchingLine(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("files/data", []byte(strings.Repeat("x", 8192)+"\r\nneedle\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.IsWizard = true
	// Toast's file_grep keeps the carriage return: the match is "needle\r".
	ctx.ServerOptions = &task.PendingServerOptions{MaxStringConcat: 7}
	opened := builtinFileOpen(ctx, []types.Value{types.NewStr("data"), types.NewStr("r-tn")})
	if opened.IsError() {
		t.Fatal(opened.Error)
	}
	defer builtinFileClose(ctx, []types.Value{opened.Val})
	got := builtinFileGrep(ctx, []types.Value{opened.Val, types.NewStr("needle")})
	if got.IsError() || got.Val.Len() != 1 || got.Val.Elements()[0].Elements()[0].Str() != "needle\r" {
		t.Fatalf("grep returned flow %v, error %s, value %v", got.Flow, got.Error, got.Val)
	}
}

func TestFileRootConfinesPathBuiltins(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"files", "files/inside", "sibling"} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile("sibling/data", []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("sibling/child", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../sibling", "files/outside"); err != nil {
		if os.IsPermission(err) {
			t.Skipf("cannot create directory symlink: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink("inside", "files/local"); err != nil {
		t.Fatal(err)
	}
	ctx := newTestExecution()
	ctx.IsWizard = true
	str := types.NewStr
	opened := builtinFileOpen(ctx, []types.Value{str("local/data"), str("w-tn")})
	if opened.IsError() {
		t.Fatal(opened.Error)
	}
	builtinFileClose(ctx, []types.Value{opened.Val})
	if _, err := os.Stat("files/inside/data"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		call BuiltinFunc
		args []types.Value
	}{
		{"open", builtinFileOpen, []types.Value{str("outside/data"), str("w-tn")}},
		{"stat", builtinFileStat, []types.Value{str("outside")}},
		{"list", builtinFileList, []types.Value{str("outside")}},
		{"mkdir", builtinFileMkdir, []types.Value{str("outside/new")}},
		{"rename", builtinFileRename, []types.Value{str("inside/data"), str("outside/data")}},
		{"chmod", builtinFileChmod, []types.Value{str("outside/data"), str("600")}},
		{"remove", builtinFileRemove, []types.Value{str("outside/data")}},
		{"rmdir", builtinFileRmdir, []types.Value{str("outside/child")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.call(ctx, test.args); !got.IsError() {
				t.Fatalf("operation returned %v", got.Val)
			}
		})
	}
}
