package server

import (
	"context"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"strings"
	"time"
)

const proxyLookupTimeout = 10 * time.Second

// proxyCommandResult applies ToastStunt's proxy_connected (server.cc) to a
// login line from a trusted proxy that begins with "PROXY". It returns the
// command do_login_command receives: empty after a successful rewrite,
// otherwise the first space-delimited word, because proxy_connected tokenizes
// the command in place with strtok before it can fail.
func proxyCommandResult(conn *Connection, line string) string {
	fields := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' })
	if len(fields) < 6 {
		return fields[0]
	}
	ip, serverPort, ok := parseProxyEndpoint(fields[2], fields[5])
	if !ok {
		return fields[0]
	}
	conn.RewriteProxyName(ip, serverPort)
	slog.Info("proxy name rewritten", slog.Int64("conn_id", conn.ID), slog.String("addr", ip))
	return ""
}

// parseProxyEndpoint mirrors network.cc rewrite_connection_name:
// getaddrinfo(source, port) must succeed, the address is the first result
// formatted by inet_ntop, and the server port is (uint16_t)atoi(port).
func parseProxyEndpoint(source, port string) (string, int64, bool) {
	if !validProxyService(port) {
		return "", 0, false
	}
	addr, ok := resolveProxySource(source)
	if !ok {
		return "", 0, false
	}
	return addr.String(), proxyServerPort(port), true
}

func resolveProxySource(source string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(source); err == nil {
		return addr.WithZone(""), true
	}
	if addr, ok := parseInetAton(source); ok {
		return addr, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), proxyLookupTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", source)
	if err != nil || len(addrs) == 0 {
		return netip.Addr{}, false
	}
	return addrs[0].WithZone(""), true
}

// validProxyService accepts what glibc getaddrinfo accepts as a TCP service:
// an optional '+' followed by decimal digits, or a known service name.
func validProxyService(port string) bool {
	allDigits := func(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
	switch {
	case strings.HasPrefix(port, "+"):
		return allDigits(port[1:])
	case strings.HasPrefix(port, "-"):
		return false
	case allDigits(port):
		return true
	}
	_, err := net.LookupPort("tcp", port)
	return err == nil
}

// proxyServerPort is (uint16_t)atoi(port) for a service validProxyService
// accepted: glibc atoi is strtol, which saturates at LONG_MAX, over the
// leading digits; a service name has none and yields 0.
func proxyServerPort(port string) int64 {
	digits := strings.TrimPrefix(port, "+")
	var value uint64
	for i := 0; i < len(digits) && digits[i] >= '0' && digits[i] <= '9'; i++ {
		digit := uint64(digits[i] - '0')
		if value > (math.MaxInt64-digit)/10 {
			value = math.MaxInt64
			break
		}
		value = value*10 + digit
	}
	return int64(uint16(value))
}

// parseInetAton accepts the IPv4 forms glibc's inet_aton accepts and
// getaddrinfo treats as numeric: one to four parts, each decimal, octal
// (leading 0) or hex (leading 0x), with the last part filling the remaining
// bytes.
func parseInetAton(text string) (netip.Addr, bool) {
	parts := strings.Split(text, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	values := make([]uint64, len(parts))
	for i, part := range parts {
		value, ok := parseInetAtonPart(part)
		if !ok {
			return netip.Addr{}, false
		}
		values[i] = value
	}
	last := values[len(values)-1]
	if last > math.MaxUint32>>(8*(len(values)-1)) {
		return netip.Addr{}, false
	}
	var address uint64
	for i, value := range values[:len(values)-1] {
		if value > 0xff {
			return netip.Addr{}, false
		}
		address |= value << (24 - 8*i)
	}
	address |= last
	return netip.AddrFrom4([4]byte{byte(address >> 24), byte(address >> 16), byte(address >> 8), byte(address)}), true
}

func parseInetAtonPart(part string) (uint64, bool) {
	if part == "" || part[0] < '0' || part[0] > '9' {
		return 0, false
	}
	base := uint64(10)
	digits := part
	if part[0] == '0' {
		if len(part) > 1 && (part[1] == 'x' || part[1] == 'X') {
			base, digits = 16, part[2:]
		} else {
			base, digits = 8, part[1:]
		}
	}
	if base == 16 && digits == "" {
		return 0, false
	}
	var value uint64
	for _, c := range digits {
		var digit uint64
		switch {
		case c >= '0' && c <= '9':
			digit = uint64(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			digit = uint64(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			digit = uint64(c-'A') + 10
		default:
			return 0, false
		}
		if digit >= base {
			return 0, false
		}
		value = value*base + digit
		if value > math.MaxUint32 {
			return 0, false
		}
	}
	return value, true
}
