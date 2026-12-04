package dbtool

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/config"
	dbformat "github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/types"
)

func copyWASMExample(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	data, err := os.ReadFile("../wasmbuiltins/testdata/example.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "example.wasm"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEvalWASMComponentLifecycle(t *testing.T) {
	dir := copyWASMExample(t)
	options := config.DefaultOptions()
	options.WASMDirectory = dir
	var out, errOut bytes.Buffer
	input := `answer = wasm_call("example.add", 20, 22); wasm_unload("example"); wasm_load("example"); return {answer, wasm_call("example.greet", "MOO")};`
	if err := EvalExpression(&out, &errOut, evalStore(t), input, options); err != nil {
		t.Fatalf("eval: %v\n%s", err, errOut.String())
	}
	if got := out.String(); got != "=> {42, \"Hello, MOO!\"}\n" {
		t.Fatalf("result: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.wasm"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EvalExpression(&out, &errOut, evalStore(t), "1", options); err == nil || !strings.Contains(errOut.String(), "configure WASM builtins") {
		t.Fatalf("startup admitted corrupt directory: %v", err)
	}
}

func TestOfflineCheckpointRunUsesConfiguredWASM(t *testing.T) {
	options := config.DefaultOptions()
	options.WASMDirectory = copyWASMExample(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	if err := dbformat.WriteCheckpoint(source, evalStore(t), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "world.moo")
	if err := os.WriteFile(program, []byte(`add_property(#0, "wasm_answer", wasm_call("example.add", 20, 22), {#3, "rw"});`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteOfflineCheckpoint(io.Discard, source+".new", options, false, false, program); err != nil {
		t.Fatal(err)
	}
	database, err := dbformat.LoadDatabaseReadOnly(source + ".new.new")
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.NewStoreFromDatabase()
	if err != nil {
		t.Fatal(err)
	}
	got, code := store.DirectTxn().PropertyValue(0, "wasm_answer")
	if code != types.E_NONE || !got.Equal(types.NewInt(42)) {
		t.Fatalf("saved wasm_answer = %v (%v), want 42", got, code)
	}
}

func TestOfflineCheckpointRunRejectsInvalidWASM(t *testing.T) {
	options := config.DefaultOptions()
	options.WASMDirectory = t.TempDir()
	if err := os.WriteFile(filepath.Join(options.WASMDirectory, "invalid.wasm"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	if err := dbformat.WriteCheckpoint(source, evalStore(t), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "world.moo")
	if err := os.WriteFile(program, []byte("return 0;"), 0600); err != nil {
		t.Fatal(err)
	}

	err := WriteOfflineCheckpoint(io.Discard, source+".new", options, false, false, program)
	if err == nil || !strings.Contains(err.Error(), "configure WASM builtins") {
		t.Fatalf("run with invalid WASM = %v, want WASM configuration error", err)
	}
	if _, err := os.Stat(source + ".new.new"); !os.IsNotExist(err) {
		t.Fatalf("unexpected checkpoint after invalid WASM: %v", err)
	}
	if err := WriteOfflineCheckpoint(io.Discard, source+".new", options, false, false, ""); err != nil {
		t.Fatalf("checkpoint-only conversion: %v", err)
	}
}
