package builtins

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// A failed transfer has the text of curl_easy_strerror, as in Toast.
func TestCurlFailuresUseLibcurlText(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijack := func(reply string) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.WriteString(conn, reply)
			_ = conn.Close()
		}
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/other":
			http.Redirect(w, r, "ftp://127.0.0.1/", http.StatusFound)
		case "/slow":
			<-release
		case "/silent":
			hijack("")
		case "/partial":
			hijack("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc")
		default:
			_, _ = io.WriteString(w, "fine")
		}
	}))
	defer server.Close()
	defer close(release)
	closed := httptest.NewServer(nil)
	closed.Close()

	ctx, _ := threadedCtx()
	ctx.ThreadMode = false
	ctx.BeforeIrreversibleEffect = nil
	for _, test := range []struct {
		url, want string
		options   types.Value
		endpoint  *httptest.Server
	}{
		{url: server.URL + "/loop", options: curlTestOptions("follow_redirects", types.NewInt(2)), want: "Number of redirects hit maximum amount"},
		{url: server.URL + "/other", options: curlTestOptions("follow_redirects", types.NewInt(2)), want: "Unsupported protocol"},
		{url: server.URL + "/slow", options: curlTestOptions("timeout", types.NewInt(1)), want: "Timeout was reached"},
		{url: server.URL + "/silent", want: "Server returned nothing (no headers, no data)"},
		{url: server.URL + "/partial", want: "Transferred a partial file"},
		{url: closed.URL, endpoint: closed, want: "Couldn't connect to server"},
		{url: "http://no.such.host.invalid/", want: "Couldn't resolve host name"},
		{url: "ftp://127.0.0.1/", want: "Unsupported protocol"},
		{url: "file:///etc/passwd", want: "Unsupported protocol"},
		{url: "", want: "URL using bad/illegal format or missing URL"},
		{url: "http://", want: "URL using bad/illegal format or missing URL"},
		{url: "http://[/", want: "URL using bad/illegal format or missing URL"},
	} {
		if test.endpoint == nil {
			test.endpoint = server
		}
		allowCurlTestEndpoint(t, ctx, test.endpoint)
		args := []types.Value{types.NewStr(test.url)}
		if !test.options.IsNone() {
			args = append(args, test.options)
		}
		got := admitTestBuiltin("curl", ctx, args)
		want := errorMap(types.E_INVARG, test.want).Val
		if !got.IsNormal() || !got.Val.Equal(want) {
			t.Errorf("curl(%q) = %+v, want %s", test.url, got, want)
		}
	}

	allowCurlTestEndpoint(t, ctx, server)
	got := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(strings.TrimPrefix(server.URL, "http://") + "/x")})
	if !got.IsNormal() || !got.Val.Equal(types.NewStr("fine")) {
		t.Errorf("curl() of a URL without a scheme = %+v, want the page over HTTP", got)
	}
}

func TestOpenNetworkConnectionErrorCodes(t *testing.T) {
	for _, test := range []struct {
		port int64
		dial error
		code types.ErrorCode
		want string
	}{
		{1, &net.OpError{Op: "dial", Err: syscall.ENETUNREACH}, types.E_INVARG, "Connection failure"},
		{1, &net.OpError{Op: "dial", Err: syscall.EINVAL}, types.E_QUOTA, "Connection failure"},
		{1, errors.New("other"), types.E_INVARG, "Connection failure"},
		{0, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, types.E_INVARG, "Connection failure"},
		{-1, nil, types.E_INVARG, "getaddrinfo error"},
	} {
		ctx := wizardNetworkCtx(&stubConnManager{dialErr: test.dial})
		result := builtinOpenNetworkConnection(ctx, []types.Value{types.NewStr("127.0.0.1"), types.NewInt(test.port)})
		if !result.IsError() || result.Error != test.code || result.ErrorMessage() != test.want {
			t.Errorf("port %d, dial error %v: %+v, want %v %q", test.port, test.dial, result, test.code, test.want)
		}
	}
}
