package builtins

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast's url_encode() and url_decode() call libcurl, so curl.cc refuses them
// while outbound networking is off. Mongoose's fork has no such check.
func TestURLBuiltinsNeedOutboundNetwork(t *testing.T) {
	for builtin, want := range map[string]string{"url_encode": "a%2520b", "url_decode": "a b"} {
		ctx := newTestExecution()
		ctx.RuntimeOptions.OutboundNetwork = false
		args := []types.Value{types.NewStr("a%20b")}
		result := admitTestBuiltin(builtin, ctx, args)
		if result.Error != types.E_PERM || result.Val.String() != `{E_PERM, "Outbound network connections are disabled.", 0}` {
			t.Errorf("%s with networking off = %+v, want E_PERM", builtin, result)
		}
		for _, allow := range []*bool{&ctx.RuntimeOptions.OutboundNetwork, &ctx.RuntimeOptions.OfflineURLCoding} {
			*allow = true
			if result := admitTestBuiltin(builtin, ctx, args); !result.IsNormal() || result.Val.Str() != want {
				t.Errorf("%s = %+v, want %q", builtin, result, want)
			}
			*allow = false
		}
	}
}

// curl_easy_escape in the libcurl 7.88 Toast links holds its result and a NUL
// in at most 24,000,000 bytes.
func TestURLEncodeLengthLimit(t *testing.T) {
	ctx := newTestExecution()
	for _, tc := range []struct {
		name, text string
		want       types.ErrorCode
	}{
		{"plain below", strings.Repeat("a", 23_999_999), types.E_NONE},
		{"plain at", strings.Repeat("a", 24_000_000), types.E_INVARG},
		{"escaped below", strings.Repeat(" ", 7_999_999) + "aa", types.E_NONE},
		{"escaped at", strings.Repeat(" ", 8_000_000), types.E_INVARG},
	} {
		if result := admitTestBuiltin("url_encode", ctx, []types.Value{types.NewStr(tc.text)}); result.Error != tc.want {
			t.Errorf("%s: error %v, want %v", tc.name, result.Error, tc.want)
		}
	}
}
