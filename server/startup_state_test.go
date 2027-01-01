package server

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func TestStartupSetsSystemIntegerLimits(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	tx := store.DirectTxn()
	if errCode := tx.DefineProperty(0, "maxint", dbstore.NewProperty(types.NewInt(5), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatal(errCode)
	}
	setSystemIntegerLimits(store)
	if got, errCode := tx.PropertyValue(0, "maxint"); errCode != types.E_NONE || !got.Equal(types.NewInt(9223372036854775807)) {
		t.Errorf("#0.maxint = %v (%v)", got, errCode)
	}
	if _, errCode := tx.PropertyValue(0, "minint"); errCode != types.E_PROPNF {
		t.Errorf("#0.minint = %v, want it left undefined", errCode)
	}
	if errCode := tx.DefineProperty(0, "minint", dbstore.NewProperty(types.NewStr("x"), 0, dbstore.PropRead, false, true)); errCode != types.E_NONE {
		t.Fatal(errCode)
	}
	setSystemIntegerLimits(store)
	if got, errCode := tx.PropertyValue(0, "minint"); errCode != types.E_NONE || !got.Equal(types.NewInt(-9223372036854775807)) {
		t.Errorf("#0.minint = %v (%v)", got, errCode)
	}
}

func TestObjectLabel(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 9, 0)
	if got := objectLabel(store, 9); got != "test (#9)" {
		t.Errorf("label = %q", got)
	}
	if got := objectLabel(store, 10); got != "#10" {
		t.Errorf("label of a missing object = %q", got)
	}
}

func TestPanicLogsPanicDumping(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := &Server{store: store, runtime: rt, input: NewInputProcessor(store, rt), connManager: NewConnectionManager(0),
		dbPath: filepath.Join(t.TempDir(), "panic.db"), ctx: ctx, cancel: cancel}
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	_ = server.Panic("test")
	if log := output.String(); strings.Count(log, "PANIC-DUMPING") != 1 {
		t.Errorf("log = %s, want one PANIC-DUMPING record", log)
	}
}

func TestDefaultFlushCommandOption(t *testing.T) {
	for _, test := range []struct {
		value types.Value
		line  string
		want  bool
	}{
		{types.NewStr(".abort"), ".abort", true},
		{types.NewStr(""), ".flush", false},
		{types.NewInt(5), ".flush", false},
		{types.NewList(nil), ".flush", false},
	} {
		processor, cm, store := loginMessageSetup(t, nil)
		tx := store.DirectTxn()
		for name, value := range map[string]types.Value{"server_options": types.NewObj(0), "default_flush_command": test.value} {
			if errCode := tx.DefineProperty(0, name, dbstore.NewProperty(value, 2, dbstore.PropRead, false, true)); errCode != types.E_NONE {
				t.Fatal(errCode)
			}
		}
		conn := cm.NewConnectionFromTransport(stubTransport{})
		t.Cleanup(conn.cancel)
		if got := processor.runtime.Session().MatchesFlushCommand(conn.ID, test.line); got != test.want {
			t.Errorf("default_flush_command = %s: %q flushes = %v, want %v", test.value, test.line, got, test.want)
		}
	}
}
