package server

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadProxyPrelude(t *testing.T) {
	for _, test := range []struct {
		name    string
		wire    string
		source  string
		accept  bool
		invalid bool
	}{
		{name: "ordinary line", wire: "\r\nnext\r\n"},
		{name: "ordinary prefix", wire: "PROXYING\r\n"},
		{name: "unterminated ordinary input", wire: "PROX"},
		{name: "IPv4", wire: "PROXY TCP4 192.0.2.1 192.0.2.2 0 65535\r\n", source: "192.0.2.1", accept: true},
		{name: "IPv6", wire: "PROXY TCP6 2001:db8::1 2001:db8::2 1 443\r\n", source: "2001:db8::1", accept: true},
		{name: "unknown", wire: "PROXY UNKNOWN\r\n", accept: true},
		{name: "maximal unknown", wire: "PROXY UNKNOWN " + strings.Repeat("x", 91) + "\r\n", accept: true},
		{name: "excess length", wire: "PROXY UNKNOWN " + strings.Repeat("x", 92) + "\r\n", invalid: true},
		{name: "bare LF", wire: "PROXY UNKNOWN\n", invalid: true},
		{name: "bare CR", wire: "PROXY UNKNOWN\rx", invalid: true},
		{name: "unsupported family", wire: "PROXY INVALID\r\n", invalid: true},
		{name: "missing fields", wire: "PROXY TCP4 192.0.2.1\r\n", invalid: true},
		{name: "invalid destination", wire: "PROXY TCP4 192.0.2.1 2001:db8::1 80 443\r\n", invalid: true},
		{name: "invalid port", wire: "PROXY TCP4 192.0.2.1 192.0.2.2 80 65536\r\n", invalid: true},
		{name: "noncanonical port", wire: "PROXY TCP4 192.0.2.1 192.0.2.2 080 443\r\n", invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const payload = "next command\r\n"
			wire := test.wire
			if test.accept {
				wire += payload
			}
			transport := &TCPTransport{reader: bufio.NewReader(iotest.OneByteReader(strings.NewReader(wire)))}
			source, accepted, err := transport.readProxyPrelude()
			if test.invalid {
				if accepted || source != "" || !errors.Is(err, errInvalidProxyPrelude) {
					t.Fatalf("invalid prelude returned %q, %t, %v", source, accepted, err)
				}
				return
			}
			if err != nil || source != test.source || accepted != test.accept {
				t.Fatalf("readProxyPrelude = %q, %t, %v, want %q, %t, nil", source, accepted, err, test.source, test.accept)
			}
			want := wire
			if test.accept {
				want = payload
			}
			got, err := io.ReadAll(transport.reader)
			if err != nil || string(got) != want {
				t.Fatalf("remaining input = %q, %v, want %q", got, err, want)
			}
		})
	}
}
