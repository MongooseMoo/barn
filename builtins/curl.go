package builtins

import (
	"bytes"
	"context"
	"io"
	"net/http"
	neturl "net/url"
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
		return curlRequest(requestCtx, rawURL, includeHeaders, timeout, stringLimit)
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
	return request()
}

func curlTimeout(seconds int64) time.Duration {
	if seconds <= 0 {
		return 5 * time.Second
	}
	const maxCurlTimeoutSeconds = 300
	return time.Duration(min(seconds, maxCurlTimeoutSeconds)) * time.Second
}

func curlRequest(ctx context.Context, rawURL string, includeHeaders bool, timeout time.Duration, stringLimit int) types.Result {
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
	client := &http.Client{Timeout: timeout}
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
		function("curl", builtinCurl, 1, 3, 2, -1, 0).withEffect(ImplementationOwned).withCapability(config.Network),
	}
}
