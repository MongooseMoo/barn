package server

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
)

func TestOutboundPolicyChecksResolvedDialTarget(t *testing.T) {
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = 127.0.0.1:18416"), "fixture policy")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, resolved, fallback, expectedDial string
		policy                                 *config.OutboundPolicy
		port                                   int64
	}{
		{name: "loopback default", resolved: "127.0.0.1", port: 18416},
		{name: "private resolution", resolved: "10.0.0.42", port: 18416},
		{name: "link local resolution", resolved: "169.254.1.2", port: 18416},
		{name: "mapped loopback", resolved: "::ffff:127.0.0.1", port: 18416},
		{name: "denied first answer", resolved: "127.0.0.1", fallback: "192.0.2.42", port: 18416},
		{name: "wrong port", resolved: "127.0.0.1", policy: options.OutboundAllowlist, port: 18417},
		{name: "exact exception", resolved: "127.0.0.1", policy: options.OutboundAllowlist, port: 18416, expectedDial: "127.0.0.1:18416"},
		{name: "first allowed answer", resolved: "192.0.2.42", fallback: "127.0.0.1", port: 18416, expectedDial: "192.0.2.42:18416"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := builtins.OutboundConnection{Host: "fixture.invalid", Port: tc.port, Policy: tc.policy}
			lookup := func(_ context.Context, family, host string) ([]netip.Addr, error) {
				if family != "ip4" || host != request.Host {
					t.Fatalf("lookup (%s, %s), want (ip4, %s)", family, host, request.Host)
				}
				addresses := []netip.Addr{netip.MustParseAddr(tc.resolved)}
				if tc.fallback != "" {
					addresses = append(addresses, netip.MustParseAddr(tc.fallback))
				}
				return addresses, nil
			}
			var calls int
			dial := func(_ context.Context, network, address string) (net.Conn, error) {
				calls++
				if network != "tcp4" || address != tc.expectedDial {
					t.Fatalf("dial (%s, %s), want (tcp4, %s)", network, address, tc.expectedDial)
				}
				local, remote := net.Pipe()
				t.Cleanup(func() { _ = remote.Close() })
				return local, nil
			}
			conn, err := dialOutbound(t.Context(), "ip4", "tcp4", request, nil, lookup, dial)
			if tc.expectedDial == "" {
				if conn != nil || calls != 0 || !errors.Is(err, config.ErrOutboundDestination) {
					t.Fatalf("denied result conn=%v calls=%d err=%v", conn, calls, err)
				}
				return
			}
			if conn == nil || calls != 1 || err != nil {
				t.Fatalf("allowed result conn=%v calls=%d err=%v", conn, calls, err)
			}
			_ = conn.Close()
		})
	}
}
