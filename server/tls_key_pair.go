package server

import (
	"crypto/sha256"
	"crypto/tls"
	"os"
	"sync/atomic"
)

// listenerKeyPair caches parsing, with each handshake reading both files to
// observe rotations and read errors immediately.
type listenerKeyPair struct {
	certPath string
	keyPath  string
	parsed   atomic.Pointer[parsedListenerKeyPair]
}

type keyPairDigest struct {
	cert [sha256.Size]byte
	key  [sha256.Size]byte
}

type parsedListenerKeyPair struct {
	digest keyPairDigest
	cert   tls.Certificate
}

func (pair *listenerKeyPair) read() (*tls.Certificate, error) {
	certPEM, err := os.ReadFile(pair.certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(pair.keyPath)
	if err != nil {
		return nil, err
	}
	digest := keyPairDigest{sha256.Sum256(certPEM), sha256.Sum256(keyPEM)}
	if cached := pair.parsed.Load(); cached != nil && cached.digest == digest {
		return &cached.cert, nil
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	parsed := &parsedListenerKeyPair{digest: digest, cert: cert}
	pair.parsed.Store(parsed)
	return &parsed.cert, nil
}
