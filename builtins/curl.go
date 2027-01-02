package builtins

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json/jsontext"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	neturl "net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

func builtinCurl(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if !ctx.RuntimeOptions.OutboundNetwork {
		return outboundDisabled()
	}
	opts, validation := parseCurlOptions(ctx, args)
	if validation.IsError() {
		return validation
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
			return types.Err(types.E_INTRPT)
		}
		requestCtx = context.WithValue(requestCtx, curlAuditKey{}, &curlAudit{programmer: programmer})
		client := &http.Client{Timeout: opts.timeout, Transport: transport}
		return curlRequest(requestCtx, rawURL, opts, stringLimit, client)
	}
	// curl() is a threaded builtin (see threaded.go). Threaded, the request is
	// issued after this slice commits and releases the commit gate; inline, it
	// is an irreversible effect inside the slice.
	if !threadedCallAllowed(ctx) {
		return types.Err(types.E_QUOTA)
	}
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
	transport.MaxResponseHeaderBytes = curlHeaderCap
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

func curlRequest(ctx context.Context, rawURL string, opts curlOptions, stringLimit int, client *http.Client) types.Result {
	if !curlScheme.MatchString(rawURL) {
		// libcurl takes a URL without a scheme for HTTP.
		rawURL = "http://" + rawURL
	}
	parsed, err := neturl.Parse(rawURL)
	if err != nil {
		return errorMap(types.E_INVARG, curlBadURL)
	}
	if !curlHTTPProtocol(parsed) {
		return errorMap(types.E_INVARG, string(curlBadProtocol))
	}
	if parsed.Host == "" {
		return errorMap(types.E_INVARG, curlBadURL)
	}
	req, err := http.NewRequestWithContext(ctx, opts.method, rawURL, bytes.NewReader(opts.body))
	if err != nil {
		return errorMap(types.E_INVARG, err.Error())
	}
	req.Header = opts.headers.Clone()
	var headers bytes.Buffer
	limit := opts.maxSize
	if stringLimit > 0 {
		limit = min(limit, stringLimit)
	}
	var redirectQuota bool
	requestClient := *client
	requestClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if opts.maxRedirects == 0 {
			return http.ErrUseLastResponse
		}
		if len(via) > opts.maxRedirects {
			return curlTooManyHops
		}
		if !curlHTTPProtocol(next.URL) {
			return curlBadProtocol
		}
		if opts.includeHeaders && !appendCurlHeaderBlock(&headers, next.Response, limit) {
			redirectQuota = true
			return errors.New("response exceeded the maximum allowed size")
		}
		return nil
	}
	resp, err := requestClient.Do(req)
	if err != nil {
		if redirectQuota {
			return curlResponseQuota(limit, stringLimit)
		}
		return curlTransferError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if opts.includeHeaders && !appendCurlHeaderBlock(&headers, resp, limit) {
		return curlResponseQuota(limit, stringLimit)
	}
	remaining := limit - headers.Len()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, int64(remaining)+1))
	if err != nil {
		return curlTransferError(ctx, err)
	}
	if len(payload) > remaining {
		return curlResponseQuota(limit, stringLimit)
	}
	if opts.includeHeaders {
		headers.Write(payload)
		payload = headers.Bytes()
	}
	var body types.Value
	if opts.parse {
		opts.jsonParser.decoder = jsontext.NewDecoder(bytes.NewReader(payload), jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))
		parsed := opts.jsonParser.read()
		if parsed.Error == types.E_QUOTA {
			return curlQuota()
		}
		if parsed.IsError() {
			return errorMap(types.E_INVARG, "Response body is not valid JSON")
		}
		body = parsed.Val
	} else {
		encoded, ok := encodeRawToBinaryBounded(payload, stringLimit)
		if !ok {
			return curlQuota()
		}
		body = types.NewStr(encoded)
	}
	if !opts.full {
		return types.Ok(body)
	}
	responseHeaders, ok := curlResponseHeaders(resp.Header, stringLimit)
	responseURL := rawURL
	if resp.Request != nil {
		responseURL = resp.Request.URL.String()
	}
	if !ok || stringLimit > 0 && len(responseURL) > stringLimit {
		return curlQuota()
	}
	return types.Ok(types.NewMap([][2]types.Value{
		{types.NewStr("status"), types.NewInt(int64(resp.StatusCode))},
		{types.NewStr("headers"), responseHeaders},
		{types.NewStr("body"), body},
		{types.NewStr("url"), types.NewStr(responseURL)},
	}))
}

func curlHTTPProtocol(url *neturl.URL) bool {
	return url.Scheme == "http" || url.Scheme == "https"
}

func appendCurlHeaderBlock(headers *bytes.Buffer, resp *http.Response, limit int) bool {
	headers.WriteString(resp.Proto + " " + resp.Status + "\r\n")
	if err := resp.Header.Write(headers); err != nil {
		return false
	}
	headers.WriteString("\r\n")
	return headers.Len() <= limit
}

func curlResponseHeaders(headers http.Header, stringLimit int) (types.Value, bool) {
	entries := make([][2]types.Value, 0, len(headers))
	for name, values := range headers {
		key, ok := encodeRawToBinaryBounded([]byte(name), stringLimit)
		if !ok {
			return types.None, false
		}
		if len(values) == 0 {
			continue
		}
		items := make([]types.Value, len(values))
		for i, value := range values {
			encoded, ok := encodeRawToBinaryBounded([]byte(strings.Trim(value, " \t")), stringLimit)
			if !ok {
				return types.None, false
			}
			items[i] = types.NewStr(encoded)
		}
		value := items[0]
		if len(items) > 1 {
			value = types.NewList(items)
		}
		entries = append(entries, [2]types.Value{types.NewStr(key), value})
	}
	return types.NewMap(entries), true
}

func curlQuota() types.Result {
	return types.Raise(types.NewErr(types.E_QUOTA), "Response exceeded the maximum allowed size", types.NewInt(0))
}

func curlResponseQuota(limit, stringLimit int) types.Result {
	// The caller's string quota remains a language-level quota error.
	if stringLimit > 0 && limit == stringLimit {
		return curlQuota()
	}
	return errorMap(types.E_QUOTA, "Response exceeded the maximum allowed size")
}

func errorMap(code types.ErrorCode, message string) types.Result {
	return types.Ok(types.NewMap([][2]types.Value{
		{types.NewStr("error"), types.NewErr(code)},
		{types.NewStr("message"), types.NewStr(message)},
	}))
}

func curlTransferError(ctx context.Context, err error) types.Result {
	if ctx.Err() != nil {
		return errorMap(types.E_INTRPT, "Transfer aborted: server is shutting down")
	}
	return errorMap(types.E_INVARG, curlErrorMessage(err))
}

const curlBadURL = "URL using bad/illegal format or missing URL"

// curlError is a refusal with libcurl's text.
type curlError string

func (e curlError) Error() string { return string(e) }

const (
	curlBadProtocol curlError = "Unsupported protocol"
	curlTooManyHops curlError = "Number of redirects hit maximum amount"
)

var curlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:/`)

// curlErrorMessage gives a failed transfer the text of curl_easy_strerror, which
// Toast returns. An error libcurl does not have keeps its own text.
func curlErrorMessage(err error) string {
	var (
		refusal     curlError
		timeout     interface{ Timeout() bool }
		lookup      *net.DNSError
		operation   *net.OpError
		certificate *tls.CertificateVerificationError
		alert       tls.AlertError
		record      tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, config.ErrOutboundDestination):
		return err.Error()
	case errors.As(err, &refusal):
		return string(refusal)
	case errors.As(err, &lookup) && !lookup.IsTimeout:
		return "Couldn't resolve host name"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout() && !errors.Is(err, syscall.ETIMEDOUT):
		return "Timeout was reached"
	case errors.As(err, &certificate):
		return "SSL peer certificate or SSH remote key was not OK"
	case errors.As(err, &record), errors.As(err, &alert):
		return "SSL connect error"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "Transferred a partial file"
	case errors.Is(err, io.EOF):
		return "Server returned nothing (no headers, no data)"
	case errors.As(err, &operation) && operation.Op == "dial":
		return "Couldn't connect to server"
	case errors.As(err, &operation) && operation.Op == "read":
		return "Failure when receiving data from the peer"
	case errors.As(err, &operation) && operation.Op == "write":
		return "Failed sending data to the peer"
	}
	return err.Error()
}

func curlDescriptors() []Descriptor {
	return []Descriptor{
		function("curl", Ambient, builtinCurl, 1, 3, 2, -1, 0).withEffect(ImplementationOwned).withCapability(config.Network),
	}
}
