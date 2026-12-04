package server

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestAcceptedInputUpdatesConnectionIdleTime(t *testing.T) {
	for _, test := range []struct {
		name   string
		tls    bool
		binary bool
		path   string
	}{
		{name: "TCP text"},
		{name: "TCP binary", binary: true},
		{name: "TLS text", tls: true},
		{name: "TLS binary", tls: true, binary: true},
		{name: "record transport", path: "record"},
		{name: "line transport", path: "line"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rt, manager, processor := connectionOptionIdentityFixture(t)
			local, peer, closePair := idleTransportPair(t, test.tls)
			socket := &binaryTransitionConn{Conn: local, reads: make(chan struct{}, 8)}
			tcp := NewTCPTransport(socket)
			var transport Transport = tcp
			switch test.path {
			case "record":
				transport = struct {
					Transport
					InputTransport
				}{tcp, tcp}
			case "line":
				transport = struct{ Transport }{tcp}
			}
			conn := manager.NewConnectionFromTransport(transport)
			conn.noInitialInput = true
			if err := manager.SwitchPlayer(types.ObjID(-conn.ID), 2); err != nil {
				t.Fatal(err)
			}
			// The fixture observes the transport queue directly, so consume
			// the switch hooks before starting the reader.
			for len(processor.inputQueue) > 0 {
				input := <-processor.inputQueue
				input.Complete()
				if input.UserHook == "" {
					t.Fatalf("unexpected input during setup: %+v", input)
				}
			}
			if test.binary {
				requireConnectionOptionEval(t, rt, `set_connection_option(#2, "binary", 1); return 1;`, "1")
			}

			past := time.Now().Add(-time.Minute)
			conn.mu.Lock()
			conn.lastInput = past
			conn.mu.Unlock()
			done := make(chan struct{})
			t.Cleanup(func() {
				closePair()
				processor.Stop()
				_ = conn.Close()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("input reader did not stop")
				}
			})
			go func() {
				defer close(done)
				processor.HandleConnection(conn)
			}()
			waitRead := func() {
				t.Helper()
				select {
				case <-socket.reads:
				case <-time.After(3 * time.Second):
					t.Fatal("input reader did not reach the transport")
				}
			}
			waitRead()
			if err := peer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(peer, "hello"); err != nil {
				t.Fatal(err)
			}
			if !test.binary {
				waitRead()
				conn.mu.Lock()
				partial := conn.lastInput
				conn.mu.Unlock()
				if !partial.Equal(past) {
					t.Fatal("an incomplete line updated last input time")
				}
				if _, err := io.WriteString(peer, "\n"); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case input := <-processor.inputQueue:
				input.Complete()
				if input.Line != "hello" || input.ConnID != conn.ID {
					t.Fatalf("input = %q for %d, want hello for %d", input.Line, input.ConnID, conn.ID)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("received input did not reach the queue")
			}
			if idle := conn.IdleSeconds(); idle >= 10 {
				t.Fatalf("idle seconds after delivered input = %d, want less than 10", idle)
			}
		})
	}
}

func idleTransportPair(t *testing.T, encrypted bool) (net.Conn, net.Conn, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peer, err := net.DialTimeout("tcp", listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	local, err := listener.Accept()
	if err != nil {
		_ = peer.Close()
		t.Fatal(err)
	}
	closePair := func() {
		_ = local.Close()
		_ = peer.Close()
	}
	t.Cleanup(closePair)
	if !encrypted {
		return local, peer, closePair
	}
	cert := selfSignedCertificate(t)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert.CertificatePEM) {
		t.Fatal("could not trust the test server certificate")
	}
	end := time.Now().Add(5 * time.Second)
	if err := local.SetDeadline(end); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(end); err != nil {
		t.Fatal(err)
	}
	serverTLS := tls.Server(local, &tls.Config{Certificates: []tls.Certificate{cert.Certificate}})
	clientTLS := tls.Client(peer, &tls.Config{RootCAs: roots, ServerName: "localhost"})
	serverHandshake := make(chan error, 1)
	go func() { serverHandshake <- serverTLS.Handshake() }()
	if err := clientTLS.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-serverHandshake; err != nil {
		t.Fatal(err)
	}
	return serverTLS, clientTLS, closePair
}
