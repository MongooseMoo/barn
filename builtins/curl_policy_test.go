package builtins

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func TestCurlDestinationPolicyOffline(t *testing.T) {
	for _, tc := range []struct {
		name, host, allow string
		redirect          bool
		requests          int
	}{
		{name: "loopback", host: "127.0.0.1:8123"},
		{name: "private", host: "10.0.0.1:8123"},
		{name: "hostname", host: "fixture.invalid:8123"},
		{name: "redirect", host: "192.0.2.1:8123", redirect: true, requests: 1},
		{name: "allowed exact port", host: "127.0.0.1:8123", allow: "127.0.0.1:8123", requests: 1},
		{name: "other port", host: "127.0.0.1:8124", allow: "127.0.0.1:8123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var policy *config.OutboundPolicy
			if tc.allow != "" {
				options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = "+tc.allow), "test")
				if err != nil {
					t.Fatal(err)
				}
				policy = options.OutboundAllowlist
			}
			dialer := curlDialer(policy)
			transport := newCurlTransport(dialer)
			client := &http.Client{Transport: transport, Timeout: time.Second}
			defer client.CloseIdleConnections()
			transport.Proxy = nil
			connections := make(chan string, 2)
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if address == "fixture.invalid:8123" {
					address = "127.0.0.1:8123"
				}
				if err := dialer.ControlContext(ctx, network, address, nil); err != nil {
					return nil, err
				}
				connections <- address
				clientSide, serverSide := net.Pipe()
				go func() {
					defer serverSide.Close()
					_ = serverSide.SetDeadline(time.Now().Add(time.Second))
					req, err := http.ReadRequest(bufio.NewReader(serverSide))
					if err != nil {
						return
					}
					_ = req.Body.Close()
					if tc.redirect {
						_, _ = fmt.Fprint(serverSide, "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:8123/\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
					} else {
						_, _ = fmt.Fprint(serverSide, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
					}
				}()
				return clientSide, nil
			}
			got := curlRequest(context.Background(), "http://"+tc.host, curlOptions{method: http.MethodGet, maxSize: curlResponseCap, maxRedirects: 1}, 0, client)
			if tc.allow != "" && tc.requests > 0 {
				if got.Flow != types.FlowNormal || got.Val.Str() != "ok" {
					t.Fatalf("expected success, got %v", got)
				}
			} else {
				if !got.IsError() || got.Error != types.E_INVARG || !strings.Contains(got.ErrorMessage(), config.ErrOutboundDestination.Error()) {
					t.Fatalf("expected typed policy error, got %v", got)
				}
			}
			if len(connections) != tc.requests {
				t.Fatalf("connections = %d, want %d", len(connections), tc.requests)
			}
		})
	}
}

func TestCurlRejectsProxyWithoutDirectFallback(t *testing.T) {
	transport := newCurlTransport(curlDialer(nil))
	client := &http.Client{Transport: transport, Timeout: time.Second}
	transport.Proxy = func(*http.Request) (*url.URL, error) {
		return checkedCurlProxy(&url.URL{Scheme: "http", Host: "proxy.invalid:80"}, nil)
	}
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, fmt.Errorf("unexpected dial")
	}
	result := curlRequest(context.Background(), "http://example.invalid", curlOptions{method: http.MethodGet, maxSize: curlResponseCap}, 0, client)
	if !result.IsError() || result.Error != types.E_INVARG || !strings.Contains(result.ErrorMessage(), "configured HTTP proxy") {
		t.Fatalf("expected typed proxy error, got %v", result)
	}
}

func TestCurlTransportRespectsSessionPolicyLifetime(t *testing.T) {
	var cache curlTransportCache
	t.Cleanup(cache.close)
	first := cache.transportFor(nil)
	if first != cache.transportFor(nil) {
		t.Fatal("same policy did not reuse transport")
	}
	options, err := config.Parse(strings.NewReader("OUTBOUND_ALLOWLIST = 127.0.0.1:8123"), "test")
	if err != nil {
		t.Fatal(err)
	}
	second := cache.transportFor(options.OutboundAllowlist)
	if second == first || second != cache.transportFor(options.OutboundAllowlist) {
		t.Fatal("transport was not separated by policy")
	}
	if reverted := cache.transportFor(nil); reverted == first || reverted == second {
		t.Fatal("reverting policy reused a retired transport")
	}
	cache.close()
	if cache.transportFor(nil) != nil {
		t.Fatal("closed session allocated a transport")
	}
}
