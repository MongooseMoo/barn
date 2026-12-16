package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/internal/app"
	"github.com/MongooseMoo/barn/internal/cli"
	"github.com/MongooseMoo/barn/internal/listener"
	"github.com/MongooseMoo/barn/profile"
	"github.com/MongooseMoo/barn/server"
)

// TestMongooseTCP is the test-only entry point for bench_players.py. Running
// the native server on the original copy preserves interrupted tasks which a
// second server's emergency-mode checkpoint would already have resumed.
func TestMongooseTCP(t *testing.T) {
	password := os.Getenv("BARN_BENCH_BOOT")
	if password == "" {
		t.Skip("only run from bench_players.py")
	}
	args := flag.Args()
	if _, err := hex.DecodeString(password); err != nil || len(password) != 32 ||
		!slices.Contains(args, "--loopback-moo-listeners") || !slices.Contains(args, "--no-outbound") {
		t.Fatal("expected isolated benchmark launch")
	}
	cfg := app.DefaultConfig()
	cfg.AfterLoad = func(s *server.Server) error {
		result := s.Runtime().Eval(2, []string{
			`am = $account_manager; if ("benchboot" in mapkeys(am.accounts)) return 0; endif`,
			fmt.Sprintf(`am:create_account("", "benchboot", "%s");`, password),
			`a = am.accounts["benchboot"]; a.players = {#2}; a.default_player = #2; a.email_verified = 1;`,
			fmt.Sprintf(`return a:validate_password("%s");`, password),
		})
		if result.CommandOutput() != "{1, 1}" {
			return fmt.Errorf("disposable benchmark account setup failed: %v", result.Result.Error)
		}
		return nil
	}
	if cli.Execute(rootWithConfig(cfg), args, os.Stdout, os.Stderr) != 0 {
		t.Fatal("benchmark server failed")
	}
}

func TestBuildListenerSpecsUsesPortShorthand(t *testing.T) {
	specs, err := buildListenerSpecs(7777, nil, true)
	if err != nil {
		t.Fatalf("build listener specs: %v", err)
	}
	if len(specs) != 1 ||
		specs[0].Protocol != listener.ProtocolTCP ||
		specs[0].Port != 7777 {
		t.Fatalf("unexpected specs: %+v", specs)
	}
}

func TestBuildListenerSpecsParsesRepeatableListenFlags(t *testing.T) {
	specs, err := buildListenerSpecs(7777, []string{
		"tcp://127.0.0.1:7788",
		"ws://:7789/moo",
	}, false)
	if err != nil {
		t.Fatalf("build listener specs: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("got %d specs, want 2", len(specs))
	}
	if specs[0].Protocol != listener.ProtocolTCP ||
		specs[0].Interface != "127.0.0.1" ||
		specs[0].Port != 7788 {
		t.Fatalf("unexpected tcp spec: %+v", specs[0])
	}
	if specs[1].Protocol != "ws" ||
		specs[1].Port != 7789 ||
		specs[1].Path != "/moo" {
		t.Fatalf("unexpected ws spec: %+v", specs[1])
	}
}

func TestBuildListenerSpecsRejectsPortAndListen(t *testing.T) {
	_, err := buildListenerSpecs(7777, []string{"tcp://:7788"}, true)
	if err == nil {
		t.Fatalf("combined -port and -listen without error")
	}
}

func TestBuildListenerSpecsRejectsInvalidListen(t *testing.T) {
	_, err := buildListenerSpecs(7777, []string{"tcp://:70000"}, false)
	if err == nil {
		t.Fatalf("accepted invalid listener spec")
	}
}

func TestListProfilesLoadsCommittedRegistry(t *testing.T) {
	registry, err := profile.LoadRegistry("../../profiles/barn/profiles.json")
	if err != nil {
		t.Fatalf("load profile registry: %v", err)
	}
	if _, ok := registry.Find("barn-linux-testdb-outbound-off"); !ok {
		t.Fatal("missing outbound-off profile")
	}
}
