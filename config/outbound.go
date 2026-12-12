package config

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
)

// ErrOutboundDestination is returned before connecting to a denied address.
var ErrOutboundDestination = errors.New("outbound destination is not allowed")

// OutboundPolicy contains immutable operator-defined exceptions to the
// default destination restrictions. A nil policy has no exceptions.
type OutboundPolicy struct {
	rules []outboundRule
}

type outboundRule struct {
	prefix netip.Prefix
	port   uint16
}

func parseOutboundPolicy(value string) (*OutboundPolicy, error) {
	policy := new(OutboundPolicy)
	for entry := range strings.SplitSeq(value, ",") {
		entry = strings.TrimSpace(entry)
		host := entry
		var port uint16
		if part, rawPort, err := net.SplitHostPort(entry); err == nil {
			number, err := strconv.ParseUint(rawPort, 10, 16)
			if err != nil || number == 0 {
				return nil, fmt.Errorf("invalid outbound allow-list port in %q", entry)
			}
			host, port = part, uint16(number)
		}
		prefix, err := netip.ParsePrefix(host)
		if err != nil {
			addr, addrErr := netip.ParseAddr(host)
			if addrErr != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("invalid outbound allow-list address or prefix in %q", entry)
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		} else if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil, fmt.Errorf("invalid outbound allow-list mapped prefix in %q", entry)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		policy.rules = append(policy.rules, outboundRule{prefix: prefix.Masked(), port: port})
	}
	return policy, nil
}

// Dialer validates each actual numeric socket destination after resolution.
// denied, if provided, can be called concurrently for distinct addresses.
func (policy *OutboundPolicy) Dialer(denied func(context.Context, netip.AddrPort)) net.Dialer {
	return net.Dialer{
		ControlContext: func(ctx context.Context, _, address string, _ syscall.RawConn) error {
			destination, err := netip.ParseAddrPort(address)
			if err == nil && policy.allows(destination) {
				return nil
			}
			if denied != nil {
				denied(ctx, destination)
			}
			return fmt.Errorf("%w: %s", ErrOutboundDestination, address)
		},
	}
}

// CheckDestination applies the policy to the numeric address and port that
// will be dialed. Callers must pass that same endpoint to the dialer.
func (policy *OutboundPolicy) CheckDestination(destination netip.AddrPort) error {
	if !policy.allows(destination) {
		return fmt.Errorf("%w: %s", ErrOutboundDestination, destination)
	}
	return nil
}

func (policy *OutboundPolicy) allows(destination netip.AddrPort) bool {
	addr := destination.Addr().Unmap().WithZone("")
	if !addr.IsValid() || destination.Port() == 0 {
		return false
	}
	if policy != nil {
		for _, rule := range policy.rules {
			if rule.prefix.Contains(addr) && (rule.port == 0 || rule.port == destination.Port()) {
				return true
			}
		}
	}
	return !addr.IsLoopback() && !addr.IsPrivate() && !addr.IsLinkLocalUnicast() &&
		!addr.IsUnspecified() && !addr.IsMulticast()
}
