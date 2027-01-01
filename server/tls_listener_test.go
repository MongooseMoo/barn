package server

import (
	"bufio"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	listenercfg "github.com/MongooseMoo/barn/internal/listener"
)

func TestAddTLSListenerReportsMetadata(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	cm := NewConnectionManager(0)

	desc, err := cm.AddListener(listenercfg.Spec{
		Protocol:           listenercfg.ProtocolTLS,
		Port:               0,
		Interface:          "127.0.0.1",
		TLSCertificatePath: certPath,
		TLSKeyPath:         keyPath,
	})
	if err != nil {
		t.Fatalf("add tls listener: %v", err)
	}
	defer func() { _ = cm.RemoveListener(desc) }()

	if desc.Protocol != listenercfg.ProtocolTLS || desc.Port != 0 {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}

	infos := cm.ListenerInfos()
	if len(infos) != 1 {
		t.Fatalf("got %d listener infos, want 1", len(infos))
	}
	info := infos[0]
	if info.Protocol != listenercfg.ProtocolTLS ||
		info.Port != 0 ||
		!info.TLS ||
		info.Interface != "127.0.0.1" {
		t.Fatalf("unexpected listener info: %+v", info)
	}
	cm.mu.Lock()
	boundPort := cm.listeners[listenerKeyFromDescriptor(desc)].boundPort
	cm.mu.Unlock()
	if boundPort <= 0 {
		t.Fatalf("runtime TLS bound port = %d, want nonzero OS port", boundPort)
	}
}

func TestRuntimeTLSListenerZeroLifecycle(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	cm := NewConnectionManager(0)
	t.Cleanup(cm.CloseListeners)
	spec := listenercfg.Spec{
		Protocol:           listenercfg.ProtocolTLS,
		Port:               0,
		Interface:          "127.0.0.1",
		TLSCertificatePath: certPath,
		TLSKeyPath:         keyPath,
	}
	want := listenercfg.Descriptor{
		Protocol: listenercfg.ProtocolTLS,
		Port:     0,
	}

	desc, err := cm.AddListener(spec)
	if err != nil {
		t.Fatalf("AddListener(TLS port 0): %v", err)
	}
	if desc != want {
		t.Errorf("AddListener(TLS port 0) descriptor = %+v, want %+v", desc, want)
	}

	infos := cm.ListenerInfos()
	if len(infos) != 1 {
		t.Fatalf("ListenerInfos() count = %d, want 1", len(infos))
	}
	if infos[0].Protocol != want.Protocol || infos[0].Port != want.Port {
		t.Errorf("ListenerInfos()[0] descriptor = %s://:%d, want %s://:%d",
			infos[0].Protocol, infos[0].Port, want.Protocol, want.Port)
	}

	boundAddr := runtimeListenerBoundAddress(t, cm, desc)

	duplicateDesc, err := cm.AddListener(spec)
	if err == nil {
		t.Errorf("AddListener(duplicate TLS descriptor 0) = %+v, want error", duplicateDesc)
		if cleanupErr := cm.RemoveListener(duplicateDesc); cleanupErr != nil {
			t.Fatalf("remove unexpectedly accepted duplicate TLS listener: %v", cleanupErr)
		}
	}
	if infos := cm.ListenerInfos(); len(infos) != 1 {
		t.Errorf("ListenerInfos() count after TLS duplicate = %d, want 1", len(infos))
	}

	if err := cm.RemoveListener(want); err != nil {
		t.Errorf("RemoveListener(TLS descriptor 0): %v", err)
		if cleanupErr := cm.RemoveListener(desc); cleanupErr != nil {
			t.Fatalf("remove actual TLS descriptor %+v after failed descriptor-0 removal: %v", desc, cleanupErr)
		}
	}
	if infos := cm.ListenerInfos(); len(infos) != 0 {
		t.Errorf("ListenerInfos() after TLS removal = %+v, want none", infos)
	}

	rebound, err := net.Listen("tcp4", boundAddr)
	if err != nil {
		t.Fatalf("bind released runtime TLS socket %s: %v", boundAddr, err)
	}
	if err := rebound.Close(); err != nil {
		t.Fatalf("close rebound TLS socket: %v", err)
	}
}

func TestStartupTLSListenerRequiresCertificateAndKey(t *testing.T) {
	cm := NewConnectionManager(0)
	_, err := cm.addListener(listenercfg.Spec{
		Protocol:  listenercfg.ProtocolTLS,
		Port:      0,
		Interface: "127.0.0.1",
	}, true)
	if err == nil {
		t.Fatalf("added tls listener without certificate and key")
	}
}

func TestRuntimeTLSListenerDefersMissingPaths(t *testing.T) {
	for _, paths := range [][2]string{{"c.pem", ""}, {"", "k.pem"}, {"", ""}} {
		cm := NewConnectionManager(0)
		t.Cleanup(cm.CloseListeners)
		_, err := cm.AddListener(listenercfg.Spec{
			Protocol:           listenercfg.ProtocolTLS,
			Interface:          "127.0.0.1",
			TLSCertificatePath: paths[0],
			TLSKeyPath:         paths[1],
		})
		if err != nil {
			t.Fatalf("listen with %q: %v", paths, err)
		}
	}
}

// Toast (network.cc network_accept_connection) loads a TLS listener's
// certificate and key files when each connection is accepted: listen()
// succeeds before the files exist, a connection is dropped while they are
// missing, and a replaced file is served to the next connection.
func TestRuntimeTLSListenerReadsKeyPairAtEachHandshake(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	cm := NewConnectionManager(0)
	t.Cleanup(cm.CloseListeners)

	desc, err := cm.AddListener(listenercfg.Spec{
		Protocol:           listenercfg.ProtocolTLS,
		Port:               0,
		Interface:          "127.0.0.1",
		TLSCertificatePath: certPath,
		TLSKeyPath:         keyPath,
	})
	if err != nil {
		t.Fatalf("AddListener with key pair not yet on disk: %v", err)
	}
	addr := runtimeListenerBoundAddress(t, cm, desc)
	first, second := selfSignedCertificate(t), selfSignedCertificate(t)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(first.CertificatePEM) || !roots.AppendCertsFromPEM(second.CertificatePEM) {
		t.Fatal("load test certificates into the root pool")
	}
	config := &tls.Config{RootCAs: roots, ServerName: "localhost"}

	dial := func() (*tls.Conn, error) {
		dialer := &net.Dialer{Timeout: 2 * time.Second}
		return tls.DialWithDialer(dialer, "tcp", addr, config)
	}
	if conn, err := dial(); err == nil {
		_ = conn.Close()
		t.Fatal("handshake succeeded with no key pair on disk")
	}

	install := func(cert testCertificate) {
		if err := os.WriteFile(certPath, cert.CertificatePEM, 0o600); err != nil {
			t.Fatalf("write cert: %v", err)
		}
		if err := os.WriteFile(keyPath, cert.PrivateKeyPEM, 0o600); err != nil {
			t.Fatalf("write key: %v", err)
		}
	}
	served := func() []byte {
		conn, err := dial()
		if err != nil {
			t.Fatalf("tls dial: %v", err)
		}
		defer conn.Close()
		return conn.ConnectionState().PeerCertificates[0].Raw
	}

	install(first)
	for range 4 {
		if got := served(); string(got) != string(first.Certificate.Certificate[0]) {
			t.Fatal("connection was not served the installed certificate")
		}
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatalf("remove key: %v", err)
	}
	if conn, err := dial(); err == nil {
		_ = conn.Close()
		t.Fatal("handshake succeeded after removing a previously loaded key")
	}
	unmatched := selfSignedCertificate(t)
	if err := os.WriteFile(keyPath, unmatched.PrivateKeyPEM, 0o600); err != nil {
		t.Fatalf("install unmatched key: %v", err)
	}
	if conn, err := dial(); err == nil {
		_ = conn.Close()
		t.Fatal("handshake succeeded with a key that does not match the certificate")
	}
	install(second)
	for range 4 {
		if got := served(); string(got) != string(second.Certificate.Certificate[0]) {
			t.Fatal("connection after replacing the files was not served the new certificate")
		}
	}
}

func TestTLSListenerReadsReplacementWithSameSizeAndMtime(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	pair := listenerKeyPair{certPath: certPath, keyPath: keyPath}
	first, err := pair.read()
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(certPath)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the private key and all certificate fields except the serial number.
	template := *first.Leaf
	template.SerialNumber = big.NewInt(2)
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, template.PublicKey, first.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(certPath, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("certificate rewrite changed file identity, size, or modification time")
	}
	second, err := pair.read()
	if err != nil || second.Leaf.SerialNumber.Int64() != 2 {
		t.Fatalf("next certificate read = %v, want certificate serial 2", err)
	}
}

func TestTLSListenerFollowsReplacedKeySymlink(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	dir := filepath.Dir(certPath)
	link := filepath.Join(dir, "key-link")
	if err := os.Symlink(keyPath, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Fatal(err)
	}
	pair := listenerKeyPair{certPath: certPath, keyPath: link}
	if _, err := pair.read(); err != nil {
		t.Fatal(err)
	}
	// A link replacement that still exists but now points to a directory fails
	// the very next read even though the old key's target remains readable.
	newLink := filepath.Join(dir, "replacement")
	if err := os.Symlink(dir, newLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newLink, link); err != nil {
		t.Fatal(err)
	}
	if _, err := pair.read(); err == nil {
		t.Fatal("read succeeded after the key link was replaced by a directory link")
	}
}

func TestTLSListenerRejectsReadPermissionRemoval(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires an unprivileged POSIX test process")
	}
	certPath, keyPath := writeSelfSignedCertificate(t)
	pair := listenerKeyPair{certPath: certPath, keyPath: keyPath}
	if _, err := pair.read(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keyPath, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := pair.read(); !os.IsPermission(err) {
		t.Fatalf("read after permission removal = %v, want permission error", err)
	}
}

func TestConcurrentTLSListenerReadsShareParsedCertificate(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	pair := listenerKeyPair{certPath: certPath, keyPath: keyPath}
	const workers = 16
	var results [workers]*tls.Certificate
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Go(func() {
			<-start
			cert, err := pair.read()
			if err != nil {
				t.Errorf("load certificate: %v", err)
				return
			}
			results[i] = cert
		})
	}
	close(start)
	wg.Wait()
	if results[0] == nil {
		t.Fatal("no cached certificate")
	}
	for i, result := range results[1:] {
		if result != results[0] {
			t.Errorf("reader %d did not reuse the validated certificate", i+1)
		}
	}
}

func TestTLSLineTransportReadsAfterHandshake(t *testing.T) {
	cert := selfSignedCertificate(t)
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		tlsConn := tls.Server(serverConn, &tls.Config{Certificates: []tls.Certificate{cert.Certificate}})
		if err := tlsConn.Handshake(); err != nil {
			errCh <- err
			return
		}
		transport := NewTCPTransport(tlsConn)
		line, err := transport.ReadLine()
		if err != nil {
			errCh <- err
			return
		}
		lineCh <- line
	}()

	client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true})
	if err := client.Handshake(); err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	if _, err := client.Write([]byte("hello tls\r\n")); err != nil {
		t.Fatalf("client write: %v", err)
	}

	select {
	case line := <-lineCh:
		if line != "hello tls" {
			t.Fatalf("got line %q, want %q", line, "hello tls")
		}
	case err := <-errCh:
		t.Fatalf("server error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for TLS line")
	}
}

func TestTLSListenerLoginAndEval(t *testing.T) {
	certPath, keyPath := writeSelfSignedCertificate(t)
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagProgrammer|dbstore.FlagWizard)
	addTestVerb(store, system, "do_login_command",
		`if (length(args) > 0 && args[1] == "connect")`,
		"  return #2;",
		"else",
		"  return #-1;",
		"endif",
	)

	rt := engine.NewRuntime(store)
	input := NewInputProcessor(store, rt)
	cm := NewConnectionManager(0)
	input.SetConnectionManager(cm)
	input.Start()
	defer input.Stop()
	defer rt.Stop()

	err := cm.BindListeners([]listenercfg.Spec{{
		Protocol:           listenercfg.ProtocolTLS,
		Port:               0,
		Interface:          "127.0.0.1",
		TLSCertificatePath: certPath,
		TLSKeyPath:         keyPath,
	}})
	if err != nil {
		t.Fatalf("bind tls listener: %v", err)
	}
	defer cm.CloseListeners()
	cm.StartAccepting()

	port := cm.ListenerInfos()[0].Port
	client, err := tls.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", port)), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	reader := bufio.NewReader(client)

	if _, err := client.Write([]byte("connect test\r\n")); err != nil {
		t.Fatalf("write login: %v", err)
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read login response: %v", err)
	}
	if strings.TrimSpace(line) != "*** Connected ***" {
		t.Fatalf("login response %q, want connected message", line)
	}

	if _, err := client.Write([]byte("eval return 3;\r\n")); err != nil {
		t.Fatalf("write eval: %v", err)
	}
	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read eval response: %v", err)
	}
	if strings.TrimSpace(line) != "{1, 3}" {
		t.Fatalf("eval response %q, want {1, 3}", line)
	}
	state := client.ConnectionState()
	conn := cm.GetConnection(2).(*Connection)
	if version, cipher := conn.NegotiatedTLS(); version != state.Version || cipher != state.CipherSuite {
		t.Fatalf("listener TLS = %x/%x, want %x/%x", version, cipher, state.Version, state.CipherSuite)
	}
}

func BenchmarkTLSListenerKeyPair(b *testing.B) {
	certPath, keyPath := writeSelfSignedCertificate(b)
	b.Run("load_and_parse", func(b *testing.B) {
		for b.Loop() {
			if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("read_and_hash_with_cached_parse", func(b *testing.B) {
		pair := listenerKeyPair{certPath: certPath, keyPath: keyPath}
		initial, err := pair.read()
		if err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			cert, err := pair.read()
			if err != nil {
				b.Fatal(err)
			}
			if cert != initial {
				b.Fatal("unchanged PEM was parsed again")
			}
		}
	})
	b.Run("read_only", func(b *testing.B) {
		for b.Loop() {
			if _, err := os.ReadFile(certPath); err != nil {
				b.Fatal(err)
			}
			if _, err := os.ReadFile(keyPath); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("concurrent_cold_cache", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			pair := listenerKeyPair{certPath: certPath, keyPath: keyPath}
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 16 {
				wg.Go(func() {
					<-start
					if _, err := pair.read(); err != nil {
						b.Error(err)
					}
				})
			}
			close(start)
			wg.Wait()
		}
	})
}

func writeSelfSignedCertificate(t testing.TB) (string, string) {
	t.Helper()
	cert := selfSignedCertificate(t)
	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")

	if err := os.WriteFile(certPath, cert.CertificatePEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, cert.PrivateKeyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

type testCertificate struct {
	tls.Certificate
	CertificatePEM []byte
	PrivateKeyPEM  []byte
}

func selfSignedCertificate(t testing.TB) testCertificate {
	t.Helper()
	return certificateFor(t, []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")})
}

// certificateForNames is a self-signed certificate valid only for the given
// DNS names (no IP address).
func certificateForNames(t *testing.T, names ...string) testCertificate {
	t.Helper()
	return certificateFor(t, names, nil)
}

func certificateFor(t testing.TB, names []string, ips []net.IP) testCertificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate private key: %v", err)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     names,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("parse key pair: %v", err)
	}
	return testCertificate{
		Certificate:    cert,
		CertificatePEM: certPEM,
		PrivateKeyPEM:  keyPEM,
	}
}
