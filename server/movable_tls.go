package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"

	"github.com/MongooseMoo/turnover"
)

// movableSuites are the cipher suites whose connections turnover can move.
var movableSuites = []uint16{
	tls.TLS_AES_128_GCM_SHA256, tls.TLS_AES_256_GCM_SHA384, tls.TLS_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256, tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
}

// NegotiatedTLS reports only the protocol and cipher of the live socket.
func (c *Connection) NegotiatedTLS() (version, cipher uint16) {
	transport, ok := c.transport.(*TCPTransport)
	if !ok {
		return 0, 0
	}
	switch conn := transport.conn.(type) {
	case *turnover.Conn:
		if info, ok := conn.TLS(); ok {
			return info.Version, info.CipherSuite
		}
	case *tls.Conn:
		state := conn.ConnectionState()
		if state.HandshakeComplete {
			return state.Version, state.CipherSuite
		}
	}
	return 0, 0
}

// acceptTLS does the server's side of a TLS handshake. The connection can move
// to another process, except that of an old client that has none of
// movableSuites: it is served by crypto/tls. If the handshake fails the caller
// still owns socket.
func acceptTLS(socket net.Conn, config *tls.Config) (net.Conn, error) {
	tcp, ok := socket.(*net.TCPConn)
	if !ok {
		conn := tls.Server(socket, config)
		return conn, conn.Handshake()
	}
	replay := &replayConn{TCPConn: tcp}
	if offersMovableSuite(replay, config) {
		return turnover.Server(context.Background(), replay, config)
	}
	conn := tls.Server(replay, config)
	return conn, conn.Handshake()
}

// offersMovableSuite reads the client's first message, which stays in replay.
func offersMovableSuite(replay *replayConn, config *tls.Config) bool {
	movable := false
	probe := config.Clone()
	probe.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		offered := *hello
		offered.CipherSuites = slices.DeleteFunc(slices.Clone(hello.CipherSuites), func(id uint16) bool {
			return !slices.Contains(movableSuites, id)
		})
		if certificate, err := config.GetCertificate(&offered); err == nil {
			movable = offered.SupportsCertificate(certificate) == nil
		}
		return nil, errors.New("seen enough")
	}
	_ = tls.Server(helloConn{replay}, probe).Handshake()
	return movable
}

// replayConn is a socket whose first bytes can be read a second time.
type replayConn struct {
	*net.TCPConn
	again bytes.Reader
}

func (c *replayConn) Read(b []byte) (int, error) {
	if c.again.Len() > 0 {
		return c.again.Read(b)
	}
	return c.TCPConn.Read(b)
}

// helloConn reads from a replayConn's socket, keeps what it read for the
// replayConn, and sends nothing.
type helloConn struct{ *replayConn }

func (c helloConn) Read(b []byte) (int, error) {
	n, err := c.TCPConn.Read(b)
	seen, _ := io.ReadAll(&c.again)
	c.again.Reset(append(seen, b[:n]...))
	return n, err
}

func (c helloConn) Write(b []byte) (int, error) { return len(b), nil }
