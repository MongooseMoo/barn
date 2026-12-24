package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/cli"
)

func TestCommandDelivery(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
		exit int
	}{
		{"success", nil, "look\r\n", cli.ExitOK},
		{"first", []string{"--banner-wait", "1500"}, "", cli.ExitFailed},
		{"second", []string{"--inter-cmd", "1500", "-c", "next"}, "look\r\n", cli.ExitFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			log := filepath.Join(t.TempDir(), "events.jsonl")
			args := []string{"--host", "127.0.0.1", "--port", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port),
				"--max-duration", "1", "--event-log", log, "-c", "look"}
			exit := make(chan int, 1)
			go func() { exit <- cli.Execute(newRootCommand(), append(args, tc.args...), io.Discard, io.Discard) }()
			peer, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(peer)
			if code := <-exit; err != nil || string(got) != tc.want || code != tc.exit {
				t.Fatalf("received %q (%v) exit %d, want %q exit %d", got, err, code, tc.want, tc.exit)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			writes := strings.Count(tc.want, "\n")
			attempts := writes
			if tc.exit != cli.ExitOK {
				attempts++
			}
			if strings.Count(string(data), `"event":"send"`) != attempts || strings.Count(string(data), `"event":"sent"`) != writes {
				t.Fatalf("want %d attempts and %d writes, got %s", attempts, writes, data)
			}
		})
	}
}

func TestMooClientConnectsToIPv6Host(t *testing.T) {
	if os.Getenv("MOO_CLIENT_IPV6_HELPER") == "1" {
		os.Exit(cli.Execute(newRootCommand(), []string{
			"--host", "::1",
			"-p", os.Getenv("MOO_CLIENT_IPV6_PORT"),
			"--timeout", "1",
		}, os.Stdout, os.Stderr))
	}

	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer listener.Close()

	accepted := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			err = conn.Close()
		}
		accepted <- err
	}()

	port := listener.Addr().(*net.TCPAddr).Port
	cmd := exec.Command(os.Args[0], "-test.run=^TestMooClientConnectsToIPv6Host$")
	cmd.Env = append(os.Environ(),
		"MOO_CLIENT_IPV6_HELPER=1",
		"MOO_CLIENT_IPV6_PORT="+strconv.Itoa(port),
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("moo_client failed to connect to IPv6 host: %v\n%s", err, output)
	}
	if err := <-accepted; err != nil {
		t.Fatalf("accept IPv6 connection: %v", err)
	}
}

func TestMooClientPromptLogin(t *testing.T) {
	if os.Getenv("MOO_CLIENT_PROMPT_HELPER") == "1" {
		os.Exit(cli.Execute(newRootCommand(), []string{"--host", "127.0.0.1", "--port", os.Getenv("MOO_CLIENT_PROMPT_PORT"),
			"--login-prompts", "--stop-after-login", "--login-ready", "MOTD", "--banner-wait", "5000", "--inter-cmd", "5000",
			"--max-duration", "3", "--timeout", "2", "--cmd", "PROXY TCP4 test", "-c", "account", "-c", "fake-password"},
			os.Stdout, os.Stderr))
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		reader := bufio.NewReader(conn)
		for _, step := range []struct{ command, response string }{
			{"PROXY TCP4 test", "Enter your username or email:"}, {"account", "Password"}, {"fake-password", "Welcome! MOTD"},
		} {
			line, err := reader.ReadString('\n')
			if err != nil {
				serverDone <- err
				return
			}
			if strings.TrimSpace(line) != step.command {
				serverDone <- fmt.Errorf("unexpected command")
				return
			}
			if _, err := conn.Write([]byte(step.response)); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMooClientPromptLogin$")
	cmd.Env = append(os.Environ(), "MOO_CLIENT_PROMPT_HELPER=1", "MOO_CLIENT_PROMPT_PORT="+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("client: %v\n%s", err, output)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestEventLogRecordsTimingWithoutCommandText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := newEventLog(path, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	log.record(clientEvent{Event: "send", CommandIndex: 2}, time.Unix(100, 250_000_000))
	if err := log.close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var got clientEvent
	if err := json.NewDecoder(bufio.NewReader(f)).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Event != "send" || got.CommandIndex != 2 || got.ElapsedMS != 250 {
		t.Fatalf("event = %#v", got)
	}
}

func TestMaxDurationClosesConnection(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	events, err := newEventLog("", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// net.Pipe refuses SetReadDeadline once either end is closed, so set it
	// before the 10 ms timer can close the client end.
	if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	timer := startMaxDuration(client, 10*time.Millisecond, events)
	defer timer.Stop()

	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection remained open after maximum duration")
	}
}
