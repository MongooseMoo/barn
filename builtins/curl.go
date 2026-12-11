package builtins

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	neturl "net/url"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func builtinCurl(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if !ctx.RuntimeOptions.OutboundNetwork {
		return types.Err(types.E_PERM)
	}
	includeHeaders := false
	if len(args) >= 2 {
		includeHeaders = args[1].Truthy()
	}
	timeout := curlTimeout(0)
	if len(args) == 3 {
		if args[2].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		timeout = curlTimeout(args[2].Int())
	}
	rawURL := args[0].Str()
	stringLimit := ctx.Session.maxStringConcatFor(ctx.Context)
	parent := hostOf(ctx).RuntimeContext
	if parent == nil {
		parent = context.Background()
	}
	caller := ctx.Task
	policy, programmer := ctx.RuntimeOptions.OutboundAllowlist, ctx.Programmer
	session := ctx.Session
	request := func() types.Result {
		requestCtx := parent
		if caller != nil {
			killCtx := caller.KillContext()
			ctx, cancel := context.WithCancel(parent)
			defer cancel()
			stop := context.AfterFunc(killCtx, cancel)
			defer stop()
			if killCtx.Err() != nil {
				cancel()
			}
			requestCtx = ctx
		}
		transport := session.runtime.curl.transportFor(policy)
		if transport == nil {
			return curlErrorMap("builtin session is closed")
		}
		requestCtx = context.WithValue(requestCtx, curlAuditKey{}, &curlAudit{programmer: programmer})
		client := &http.Client{Timeout: timeout, Transport: transport}
		return curlRequest(requestCtx, rawURL, includeHeaders, stringLimit, client)
	}
	// curl() is a threaded builtin (see threaded.go). Threaded, the request is
	// issued after this slice commits and releases the commit gate; inline, it
	// is an irreversible effect inside the slice.
	if threadedCall(ctx) {
		return runInBackground(ctx, request)
	}
	if ctx.Context != nil {
		if !beginIrreversible(ctx, "curl") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
	}
	result := request()
	if caller != nil && ctx.Context != nil && caller.CancellationRequested() &&
		ctx.SliceContext != nil && ctx.SliceContext.Err() != nil {
		// A direct task kill can cancel the HTTP request without publishing a
		// task row. Unwind the killed slice before its MOO continuation runs.
		ctx.ConflictRetryRequested = true
		return abortedAttempt()
	}
	return result
}

func curlTimeout(seconds int64) time.Duration {
	if seconds <= 0 {
		return 5 * time.Second
	}
	const maxCurlTimeoutSeconds = 300
	return time.Duration(min(seconds, maxCurlTimeoutSeconds)) * time.Second
}

type curlAuditKey struct{}

type curlAudit struct {
	programmer types.ObjID
	warn       sync.Once
}

type curlTransportCache struct {
	mu        sync.Mutex
	policy    *config.OutboundPolicy
	transport *http.Transport
	closed    bool
}

func (cache *curlTransportCache) transportFor(policy *config.OutboundPolicy) *http.Transport {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.closed {
		return nil
	}
	if cache.transport != nil && cache.policy == policy {
		return cache.transport
	}
	if cache.transport != nil {
		cache.transport.CloseIdleConnections()
	}
	cache.policy = policy
	cache.transport = newCurlTransport(curlDialer(policy))
	return cache.transport
}

func (cache *curlTransportCache) close() {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.closed = true
	if cache.transport != nil {
		cache.transport.CloseIdleConnections()
		cache.transport = nil
	}
}

func curlDialer(policy *config.OutboundPolicy) net.Dialer {
	dialer := policy.Dialer(func(ctx context.Context, addr netip.AddrPort) {
		if audit, ok := ctx.Value(curlAuditKey{}).(*curlAudit); ok {
			audit.warn.Do(func() {
				slog.Warn("outbound destination refused", "builtin", "curl",
					"destination", addr.String(), "programmer", int64(audit.programmer))
			})
		}
	})
	dialer.Timeout = 30 * time.Second
	dialer.KeepAlive = 30 * time.Second
	return dialer
}

func newCurlTransport(dialer net.Dialer) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	transport.Proxy = func(req *http.Request) (*neturl.URL, error) {
		return checkedCurlProxy(http.ProxyFromEnvironment(req))
	}
	return transport
}

func checkedCurlProxy(proxy *neturl.URL, err error) (*neturl.URL, error) {
	if err != nil {
		return nil, err
	}
	if proxy != nil {
		return nil, errors.New("curl cannot verify outbound destinations through the configured HTTP proxy")
	}
	return nil, nil
}

func curlRequest(ctx context.Context, rawURL string, includeHeaders bool, stringLimit int, client *http.Client) types.Result {
	parsed, err := neturl.Parse(rawURL)
	if err != nil {
		return curlErrorMap(err.Error())
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return curlErrorMap("unsupported protocol")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return curlErrorMap(err.Error())
	}
	resp, err := client.Do(req)
	if err != nil {
		return curlErrorMap(err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	const bodyCap = 1 << 20
	readLimit := bodyCap
	if stringLimit > 0 && stringLimit <= bodyCap {
		readLimit = stringLimit + 1
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, int64(readLimit)))
	if err != nil {
		return curlErrorMap(err.Error())
	}
	if stringLimit > 0 && len(payload) > stringLimit {
		return types.Err(types.E_QUOTA)
	}
	encodedBody, ok := encodeRawToBinaryBounded(payload, stringLimit)
	if !ok {
		return types.Err(types.E_QUOTA)
	}
	entries := [][2]types.Value{
		{types.NewStr("status"), types.NewInt(int64(resp.StatusCode))},
		{types.NewStr("body"), types.NewStr(encodedBody)},
	}
	if includeHeaders {
		var headers bytes.Buffer
		if err := resp.Header.Write(&headers); err != nil {
			return curlErrorMap(err.Error())
		}
		encodedHeader, ok := encodeRawToBinaryBounded(headers.Bytes(), stringLimit)
		if !ok {
			return types.Err(types.E_QUOTA)
		}
		entries = append(entries, [2]types.Value{types.NewStr("headers"), types.NewStr(encodedHeader)})
	}
	result := types.NewMap(entries)
	return types.Ok(result)
}

func curlErrorMap(message string) types.Result {
	return types.Ok(types.NewMap([][2]types.Value{
		{types.NewStr("error"), types.NewStr(message)},
	}))
}

func curlDescriptors() []Descriptor {
	return []Descriptor{
		function("curl", Ambient, builtinCurl, 1, 3, 2, -1, 0).withEffect(ImplementationOwned).withCapability(config.Network),
	}
}
