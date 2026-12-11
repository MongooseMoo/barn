package builtins

import (
	"net/http"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/types"
)

const (
	curlMaxTimeoutSeconds = 300
	curlResponseCap       = 1 << 20 // Barn's transport body ceiling
	curlHeaderCap         = 256 << 10
)

type curlOptions struct {
	method                string
	headers               http.Header
	body                  []byte
	timeout               time.Duration
	maxSize, maxRedirects int
	includeHeaders        bool
	full, parse           bool
	jsonParser            jsonParser
}

func parseCurlOptions(ctx *Execution, args []types.Value) (curlOptions, types.Result) {
	maxTimeout := int64(max(1, min(serverIntOption(ctx, "curl_max_timeout", curlMaxTimeoutSeconds), curlMaxTimeoutSeconds)))
	defaultTimeout := min(maxTimeout, int64(max(1, serverIntOption(ctx, "curl_timeout", 60))))
	maxSize := int(serverIntOption(ctx, "curl_max_response_bytes", curlResponseCap))
	if maxSize <= 0 || maxSize > curlResponseCap {
		maxSize = curlResponseCap
	}
	opts := curlOptions{method: http.MethodGet, timeout: time.Duration(defaultTimeout) * time.Second, maxSize: maxSize}
	if len(args) > 1 && args[1].Type() == types.TYPE_MAP {
		if len(args) > 2 {
			return opts, curlInvalid(`The timeout argument cannot be combined with an options map; use the "timeout" option`)
		}
		if result := opts.readMap(ctx, args[1], maxTimeout); result.IsError() {
			return opts, result
		}
	} else {
		opts.includeHeaders = len(args) > 1 && args[1].Truthy()
		if len(args) > 2 {
			if args[2].Type() != types.TYPE_INT {
				return opts, types.Err(types.E_TYPE)
			}
			seconds := args[2].Int()
			if seconds < 1 || seconds > maxTimeout {
				return opts, types.Raise(types.NewErr(types.E_INVARG), "Timeout must be between 1 and $server_options.curl_max_timeout seconds", args[2])
			}
			opts.timeout = time.Duration(seconds) * time.Second
		}
	}
	if opts.parse {
		opts.jsonParser = jsonParser{
			maxDepth:    int(serverIntOption(ctx, "json_max_parse_depth", 1000)),
			stringLimit: ctx.Session.maxStringConcatFor(ctx.Context),
			listLimit:   ctx.Session.ListValueLimitForTask(ctx.Context),
			mapLimit:    ctx.Session.MapValueLimitForTask(ctx.Context),
		}
	}
	return opts, types.Ok(types.None)
}

func (opts *curlOptions) readMap(ctx *Execution, options types.Value, maxTimeout int64) types.Result {
	var haveMethod, haveBody, haveJSON bool
	var jsonValue types.Value
	for _, pair := range options.Pairs() {
		key, value := pair[0], pair[1]
		if key.Type() != types.TYPE_STR {
			return curlInvalid("Option names must be strings")
		}
		switch strings.ToLower(key.Str()) {
		case "method":
			if value.Type() != types.TYPE_STR {
				return curlInvalid(`"method" must be a string`)
			}
			opts.method = strings.ToUpper(value.Str())
			switch opts.method {
			case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
			default:
				return types.Raise(types.NewErr(types.E_INVARG), "Unsupported request method", value)
			}
			haveMethod = true
		case "headers":
			if value.Type() != types.TYPE_MAP {
				return curlInvalid(`"headers" must be a map`)
			}
			opts.headers = make(http.Header)
			if result := readCurlHeaders(opts.headers, value); result.IsError() {
				return result
			}
		case "body":
			if value.Type() != types.TYPE_STR {
				return curlInvalid(`"body" must be a (binary) string`)
			}
			var invalid bool
			opts.body, invalid = decodeBinaryString(value.Str())
			if invalid {
				return curlInvalid(`"body" is an invalid binary string`)
			}
			haveBody = true
		case "json":
			jsonValue, haveJSON = value, true
		case "timeout":
			if value.Type() != types.TYPE_INT {
				return curlInvalid(`"timeout" must be an integer`)
			}
			if value.Int() < 1 || value.Int() > maxTimeout {
				return types.Raise(types.NewErr(types.E_INVARG), `"timeout" must be between 1 and $server_options.curl_max_timeout seconds`, value)
			}
			opts.timeout = time.Duration(value.Int()) * time.Second
		case "max_size":
			if value.Type() != types.TYPE_INT || value.Int() < 1 {
				return curlInvalid(`"max_size" must be a positive integer`)
			}
			opts.maxSize = int(min(int64(opts.maxSize), value.Int()))
		case "follow_redirects":
			var count int64
			switch value.Type() {
			case types.TYPE_BOOL:
				if value.Bool() {
					count = 1
				}
			case types.TYPE_INT:
				count = value.Int()
			default:
				return curlInvalid(`"follow_redirects" must be an integer or boolean`)
			}
			if count < 0 || count > 20 {
				return types.Raise(types.NewErr(types.E_INVARG), `"follow_redirects" is out of range`, value)
			}
			if count == 1 {
				count = 5
			}
			opts.maxRedirects = int(count)
		case "parse":
			opts.parse = value.Truthy()
		case "full":
			opts.full = value.Truthy()
		case "include_headers":
			opts.includeHeaders = value.Truthy()
		default:
			return types.Raise(types.NewErr(types.E_INVARG), "Unknown curl option", key)
		}
	}
	if haveBody && haveJSON {
		return curlInvalid(`"body" and "json" cannot both be given`)
	}
	if haveBody || haveJSON {
		if !haveMethod {
			opts.method = http.MethodPost
		} else if opts.method == http.MethodGet || opts.method == http.MethodHead || opts.method == http.MethodOptions {
			return types.Raise(types.NewErr(types.E_INVARG), "This request method does not accept a body", types.NewStr(opts.method))
		}
	}
	if opts.includeHeaders && (opts.full || opts.parse) {
		return curlInvalid(`"include_headers" cannot be combined with "full" or "parse"`)
	}
	if haveJSON {
		json := builtinGenerateJson(ctx, []types.Value{jsonValue})
		if json.IsError() {
			return curlInvalid(`"json" value cannot be represented as JSON`)
		}
		opts.body = []byte(json.Val.Str())
		if opts.headers == nil {
			opts.headers = make(http.Header)
		}
		if _, present := opts.headers["Content-Type"]; !present {
			opts.headers.Set("Content-Type", "application/json")
		}
	}
	return types.Ok(types.None)
}

func readCurlHeaders(headers http.Header, options types.Value) types.Result {
	for _, pair := range options.Pairs() {
		key, value := pair[0], pair[1]
		if key.Type() != types.TYPE_STR {
			return curlInvalid("Header names must be strings")
		}
		name := key.Str()
		if name == "" || strings.IndexFunc(name, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c))
		}) >= 0 {
			return types.Raise(types.NewErr(types.E_INVARG), "Invalid header name", key)
		}
		var values []types.Value
		switch value.Type() {
		case types.TYPE_STR:
			values = []types.Value{value}
		case types.TYPE_LIST:
			values = value.Elements()
		default:
			return types.Raise(types.NewErr(types.E_INVARG), "Header values must be strings or lists of strings", key)
		}
		for _, item := range values {
			if item.Type() != types.TYPE_STR {
				return types.Raise(types.NewErr(types.E_INVARG), "Header values must be strings", key)
			}
			text := item.Str()
			if strings.IndexFunc(text, func(c rune) bool { return c < 32 && c != '\t' || c == 127 }) >= 0 {
				return types.Raise(types.NewErr(types.E_INVARG), "Invalid header value", key)
			}
			headers.Add(name, text)
		}
	}
	return types.Ok(types.None)
}

func curlInvalid(message string) types.Result {
	return types.Raise(types.NewErr(types.E_INVARG), message, types.NewInt(0))
}
