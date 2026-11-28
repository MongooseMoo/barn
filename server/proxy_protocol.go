package server

import (
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

const maxProxyPreludeBytes = 107 // PROXY protocol v1 limit, including CRLF

var errInvalidProxyPrelude = errors.New("invalid PROXY v1 prelude")

// readProxyPrelude runs before the transport interprets any bytes as Telnet
// or application data. It leaves ordinary input in the reader.
func (t *TCPTransport) readProxyPrelude() (sourceIP string, accepted bool, err error) {
	const prefix = "PROXY "
	for i := range len(prefix) {
		data, err := t.reader.Peek(i + 1)
		if i > 0 && err == io.EOF {
			return "", false, nil // partial signature is ordinary input
		}
		if err != nil {
			return "", false, err
		}
		if data[i] != prefix[i] {
			return "", false, nil
		}
	}

	for n := len(prefix) + 1; n <= maxProxyPreludeBytes; n++ {
		data, err := t.reader.Peek(n)
		if err != nil {
			return "", false, err
		}
		last := data[n-1]
		if last == '\n' && data[n-2] == '\r' {
			source, ok := parseProxyV1(string(data[len(prefix) : n-2]))
			if !ok {
				return "", false, errInvalidProxyPrelude
			}
			_, err = t.reader.Discard(n)
			return source, err == nil, err
		}
		if data[n-2] == '\r' || (last != '\r' && (last < ' ' || last > '~')) {
			return "", false, errInvalidProxyPrelude
		}
	}
	return "", false, errInvalidProxyPrelude
}

func parseProxyV1(body string) (string, bool) {
	family, _, _ := strings.Cut(body, " ")
	if family == "UNKNOWN" {
		return "", true
	}
	fields := strings.Split(body, " ")
	if len(fields) != 5 || (family != "TCP4" && family != "TCP6") {
		return "", false
	}
	for _, field := range fields[1:3] {
		addr, err := netip.ParseAddr(field)
		if err != nil || addr.Zone() != "" || addr.Is4() != (family == "TCP4") {
			return "", false
		}
		if family == "TCP6" && strings.Contains(field, ".") {
			return "", false
		}
	}
	for _, field := range fields[3:] {
		port, err := strconv.ParseUint(field, 10, 16)
		if err != nil || strconv.FormatUint(port, 10) != field {
			return "", false
		}
	}
	return fields[1], true
}
