package config

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestOutboundDestinationPolicy(t *testing.T) {
	options, err := Parse(strings.NewReader("OUTBOUND_ALLOWLIST = 127.0.0.1:8123, [fd00::/64]:443"), "test")
	if err != nil {
		t.Fatal(err)
	}
	dialer := options.OutboundAllowlist.Dialer(nil)
	for _, c := range []struct {
		address string
		allowed bool
	}{
		{"192.0.2.1:80", true},
		{"[2001:db8::1]:80", true},
		{"127.0.0.1:8123", true},
		{"[fd00::42]:443", true},
		{"127.0.0.1:8124", false},
		{"[fd00::42]:80", false},
		{"10.0.0.1:80", false},
		{"172.16.0.1:80", false},
		{"192.168.0.1:80", false},
		{"169.254.1.1:80", false},
		{"[fe80::1%local]:80", false},
		{"[::1]:80", false},
		{"[::ffff:127.0.0.1]:80", false},
		{"0.0.0.0:80", false},
		{"[::]:80", false},
		{"224.0.0.1:80", false},
		{"[ff02::1]:80", false},
		{"fixture.invalid:80", false},
	} {
		t.Run(c.address, func(t *testing.T) {
			err := dialer.ControlContext(context.Background(), "tcp", c.address, nil)
			if c.allowed && err != nil || !c.allowed && !errors.Is(err, ErrOutboundDestination) {
				t.Fatalf("validating %s: error = %v, allowed = %t", c.address, err, c.allowed)
			}
		})
	}
}

func TestOutboundAllowlistRejectsInvalidConfig(t *testing.T) {
	for _, entry := range []string{"fixture.invalid", "192.0.2.1:65536", "[::1]:0", "fd00::/129", "192.0.2.1,"} {
		t.Run(entry, func(t *testing.T) {
			_, err := Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+entry), "test")
			if err == nil {
				t.Fatal("expected config error")
			}
		})
	}
}
