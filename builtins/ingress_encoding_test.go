package builtins

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbformat "github.com/MongooseMoo/barn/db/format"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestCurlEncodesRawBytesAndEnforcesEncodedQuota(t *testing.T) {
	const rawBody = "line1\r\nline2\nlone\r~tilde\x00\x01\x7f\xff"
	const rawHeader = "text/plain; tag=~foo\t\xff"
	wantBody := "line1~0D~0Aline2~0Alone~0D~7Etilde~00~01~7F~FF"
	wantHeaders := []string{"Content-Type: text/plain; tag=~7Efoo~09~FF~0D~0A", "X-Test: first~0D~0A", "X-Test: second~0D~0A"}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/raw":
			w.Header().Set("Content-Type", rawHeader)
			w.Header().Add("X-Test", "first")
			w.Header().Add("X-Test", "second")
			_, _ = w.Write([]byte(rawBody))
		case "/expand-body":
			_, _ = io.WriteString(w, "a\r\n")
		case "/expand-header":
			w.Header().Set("Content-Type", "~~~~")
			_, _ = io.WriteString(w, "ok")
		}
	}))
	defer server.Close()
	newInlineCtx := func(t *testing.T, limit int) *Execution {
		ctx, _ := threadedCtx()
		allowCurlTestEndpoint(t, ctx, server)
		ctx.ThreadMode = false
		ctx.BeforeIrreversibleEffect = nil
		if limit > 0 {
			ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: limit})
		}
		return ctx
	}

	t.Run("encodes body and repeated response headers", func(t *testing.T) {
		ctx := newInlineCtx(t, 0)
		res := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/raw"), types.NewStr("include headers")})
		if !res.IsNormal() || res.Val.Type() != types.TYPE_STR || !strings.HasPrefix(res.Val.Str(), "HTTP/1.1 200 OK~0D~0A") || !strings.HasSuffix(res.Val.Str(), "~0D~0A~0D~0A"+wantBody) {
			t.Fatalf("legacy curl(/raw) = %+v, want raw header block and encoded body", res)
		}
		for _, want := range wantHeaders {
			if !strings.Contains(res.Val.Str(), want) {
				t.Fatalf("raw curl headers = %q, missing %q", res.Val.Str(), want)
			}
		}
		res = admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL + "/raw"), curlTestOptions("full", types.NewInt(1))})
		if res.Flow != types.FlowNormal || res.Val.Type() != types.TYPE_MAP {
			t.Fatalf("curl(/raw) = %+v, want response map", res)
		}
		body, ok := res.Val.MapGet(types.NewStr("body"))
		if !ok {
			t.Fatalf("curl(/raw) missing body key: %v", res.Val)
		}
		if body.Str() != wantBody {
			t.Fatalf("curl body = %q, want %q", body.Str(), wantBody)
		}
		headers, ok := res.Val.MapGet(types.NewStr("headers"))
		if !ok {
			t.Fatalf("curl(/raw) missing headers key: %v", res.Val)
		}
		contentType, _ := headers.MapGet(types.NewStr("Content-Type"))
		repeated, _ := headers.MapGet(types.NewStr("X-Test"))
		if contentType.Str() != "text/plain; tag=~7Efoo~09~FF" || !repeated.Equal(types.NewList([]types.Value{types.NewStr("first"), types.NewStr("second")})) {
			t.Fatalf("curl headers = %v, want encoded content type and ordered repeated test values", headers)
		}
		for _, field := range []string{body.Str(), contentType.Str()} {
			if strings.ContainsAny(field, "\r\n\x00\t") {
				t.Fatalf("encoded curl string still contains raw control bytes: %q", field)
			}
		}
	})

	t.Run("enforces quota on encoded body expansion", func(t *testing.T) {
		// "a\r\n" is 3 raw bytes but expands to "a~0D~0A" (7 bytes).
		over := admitTestBuiltin("curl", newInlineCtx(t, 6), []types.Value{types.NewStr(server.URL + "/expand-body")})
		if !over.IsError() || over.Error != types.E_QUOTA {
			t.Fatalf("curl body over encoded quota = %+v, want E_QUOTA", over)
		}
		at := admitTestBuiltin("curl", newInlineCtx(t, 7), []types.Value{types.NewStr(server.URL + "/expand-body")})
		if at.Flow != types.FlowNormal {
			t.Fatalf("curl body at encoded quota = %+v, want normal", at)
		}
		if at.Val.Type() != types.TYPE_STR || at.Val.Str() != "a~0D~0A" {
			t.Fatalf("curl body at encoded quota = %q, want %q", at.Val.Str(), "a~0D~0A")
		}
	})

	t.Run("enforces quota on encoded header expansion", func(t *testing.T) {
		args := []types.Value{types.NewStr(server.URL + "/expand-header"), types.NewInt(1)}
		unlimited := admitTestBuiltin("curl", newInlineCtx(t, 0), args)
		want := unlimited.Val
		if !unlimited.IsNormal() || want.Type() != types.TYPE_STR || !strings.Contains(want.Str(), "Content-Type: ~7E~7E~7E~7E~0D~0A") {
			t.Fatalf("curl escaped headers = %q", want.Str())
		}
		limit := len(want.Str())
		over := admitTestBuiltin("curl", newInlineCtx(t, limit-1), args)
		if !over.IsError() || over.Error != types.E_QUOTA {
			t.Fatalf("curl header over encoded quota = %+v, want E_QUOTA", over)
		}
		at := admitTestBuiltin("curl", newInlineCtx(t, limit), args)
		if at.Flow != types.FlowNormal {
			t.Fatalf("curl header at encoded quota = %+v, want normal", at)
		}
		if at.Val.Type() != types.TYPE_STR || len(at.Val.Str()) != limit {
			t.Fatalf("curl result length at encoded quota = %d, want %d", len(at.Val.Str()), limit)
		}
	})
}

func TestGetenvEncodesRawBytesAndEnforcesEncodedQuota(t *testing.T) {
	t.Setenv("BARN_INGRESS_RAW", "row1\r\nrow2\n~end\x01\x7f")
	ctx := newTestExecution()
	setProgrammerWizard(ctx.Context, true)

	res := builtinGetenv(ctx, []types.Value{types.NewStr("BARN_INGRESS_RAW")})
	if !res.IsNormal() {
		t.Fatalf("getenv(BARN_INGRESS_RAW) = %+v, want normal", res)
	}
	const want = "row1~0D~0Arow2~0A~7Eend~01~7F"
	if got := res.Val.Str(); got != want {
		t.Fatalf("getenv(BARN_INGRESS_RAW) = %q, want %q", got, want)
	}

	t.Setenv("BARN_INGRESS_QUOTA", "a\r\n")
	ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 6})
	over := builtinGetenv(ctx, []types.Value{types.NewStr("BARN_INGRESS_QUOTA")})
	if !over.IsError() || over.Error != types.E_QUOTA {
		t.Fatalf("getenv over encoded quota = %+v, want E_QUOTA", over)
	}
	ctx.Session.applyServerOptionsSnapshot(&task.PendingServerOptions{MaxStringConcat: 7})
	at := builtinGetenv(ctx, []types.Value{types.NewStr("BARN_INGRESS_QUOTA")})
	if !at.IsNormal() || at.Val.Str() != "a~0D~0A" {
		t.Fatalf("getenv at encoded quota = %+v, want a~0D~0A", at)
	}
}

func TestReadHTTPEncodesHeadersURIAndBody(t *testing.T) {
	respRaw := []byte("HTTP/1.1 200 OK\nbad\r\r\nX-Tag~1: val~2\x01\r\nContent-Length: 4\r\n\r\na\r\nb")
	respVal, _, complete := parseHTTPMessage("response", respRaw)
	if !complete || respVal.Type() != types.TYPE_MAP {
		t.Fatalf("parseHTTPMessage(response) incomplete or non-map: %+v", respVal)
	}
	headers, ok := respVal.MapGet(types.NewStr("headers"))
	if !ok || headers.Type() != types.TYPE_MAP {
		t.Fatalf("response headers = %v, want map", headers)
	}
	if v, ok := headers.MapGet(types.NewStr("X-Tag~7E1")); !ok || v.Str() != "val~7E2~01" {
		t.Fatalf("response header X-Tag~7E1 = %q (ok=%v), want %q", v.Str(), ok, "val~7E2~01")
	}
	if body, ok := respVal.MapGet(types.NewStr("body")); !ok || body.Str() != "a~0D~0Ab" {
		t.Fatalf("response body = %q, want %q", body.Str(), "a~0D~0Ab")
	}

	reqRaw := []byte("GET /~alice HTTP/1.1\r\nX-Key~Name: hi\r\n\r\n")
	reqVal, _, complete := parseHTTPMessage("request", reqRaw)
	if !complete || reqVal.Type() != types.TYPE_MAP {
		t.Fatalf("parseHTTPMessage(request) incomplete or non-map: %+v", reqVal)
	}
	if uri, ok := reqVal.MapGet(types.NewStr("uri")); !ok || uri.Str() != "/~7Ealice" {
		t.Fatalf("request uri = %q, want %q", uri.Str(), "/~7Ealice")
	}
	reqHeaders, ok := reqVal.MapGet(types.NewStr("headers"))
	if !ok {
		t.Fatal("request missing headers")
	}
	if v, ok := reqHeaders.MapGet(types.NewStr("X-Key~7EName")); !ok || v.Str() != "hi" {
		t.Fatalf("request header X-Key~7EName = %q (ok=%v), want hi", v.Str(), ok)
	}
}

func TestIngressBuiltinsRoundTripThroughCheckpoint(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("files", 0o755); err != nil {
		t.Fatal(err)
	}
	rawSample := []byte("hello\r\nworld\ntrailing\r~tilde\x00\xff")
	if err := os.WriteFile(filepath.Join("files", "ingress.dat"), rawSample, 0o644); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; x=~1\t\xff")
		_, _ = w.Write(rawSample)
	}))
	defer server.Close()

	ctx, _ := threadedCtx()
	allowCurlTestEndpoint(t, ctx, server)
	ctx.ThreadMode = false
	ctx.BeforeIrreversibleEffect = nil

	curlRes := admitTestBuiltin("curl", ctx, []types.Value{types.NewStr(server.URL), curlTestOptions("full", types.NewInt(1))})
	if !curlRes.IsNormal() {
		t.Fatalf("curl failed: %+v", curlRes)
	}
	if body, ok := curlRes.Val.MapGet(types.NewStr("body")); !ok || body.Str() != "hello~0D~0Aworld~0Atrailing~0D~7Etilde~00~FF" {
		t.Fatalf("curl body = %v", body)
	}

	t.Setenv("BARN_CHECKPOINT_ENV", "env\r\nline\r~ok")
	envRes := builtinGetenv(ctx, []types.Value{types.NewStr("BARN_CHECKPOINT_ENV")})
	if !envRes.IsNormal() {
		t.Fatalf("getenv failed: %+v", envRes)
	}

	httpVal, _, complete := parseHTTPMessage("response", []byte("HTTP/1.1 200 OK\nbad\r\r\nContent-Length: 4\r\n\r\na\r\nb"))
	if !complete {
		t.Fatal("parseHTTPMessage failed")
	}

	b64Res := builtinDecodeBase64(ctx, []types.Value{types.NewStr(base64.StdEncoding.EncodeToString(rawSample))})
	if !b64Res.IsNormal() {
		t.Fatalf("decode_base64 failed: %+v", b64Res)
	}

	jsonRes := builtinParseJson(ctx, []types.Value{types.NewStr(`"a\r\nb\r~c"`)})
	if !jsonRes.IsNormal() {
		t.Fatalf("parse_json failed: %+v", jsonRes)
	}

	readFileMode := func(mode string) types.Value {
		t.Helper()
		openRes := builtinFileOpen(ctx, []types.Value{types.NewStr("ingress.dat"), types.NewStr(mode)})
		if openRes.IsError() {
			t.Fatalf("file_open(%q): %v", mode, openRes.Error)
		}
		defer builtinFileClose(ctx, []types.Value{openRes.Val})
		readRes := builtinFileRead(ctx, []types.Value{openRes.Val, types.NewInt(1024)})
		if readRes.IsError() {
			t.Fatalf("file_read(%q): %v", mode, readRes.Error)
		}
		return readRes.Val
	}

	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(0)
	root.SetName("System")
	root.SetOwner(0)
	root.SetLocation(types.ObjNothing)
	root.SetFlags(dbstore.FlagRead | dbstore.FlagWrite | dbstore.FlagWizard)
	props := []struct {
		name string
		val  types.Value
	}{
		{"curl_resp", curlRes.Val},
		{"env_val", envRes.Val},
		{"http_resp", httpVal},
		{"b64_val", b64Res.Val},
		{"json_val", jsonRes.Val},
		{"file_text", readFileMode("r-tf")},
		{"file_binary", readFileMode("r-bf")},
	}
	propNames := make([]string, 0, len(props))
	for _, prop := range props {
		propNames = append(propNames, prop.name)
		root.SetProperty(prop.name, dbstore.NewProperty(prop.val, 0, dbstore.PropRead|dbstore.PropWrite, false, true))
	}
	root.SetPropOrder(propNames)
	root.SetPropDefsCount(len(propNames))
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("store.Add: %v", err)
	}

	checkpointPath := filepath.Join(t.TempDir(), "ingress.db")
	f, err := os.Create(checkpointPath)
	if err != nil {
		t.Fatalf("create checkpoint: %v", err)
	}
	if err := dbformat.NewWriter(f, store.Snapshot()).WriteDatabase(); err != nil {
		_ = f.Close()
		t.Fatalf("WriteDatabase failed on ingress builtin values: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}

	loaded, err := dbformat.LoadDatabaseReadOnly(checkpointPath)
	if err != nil {
		t.Fatalf("LoadDatabaseReadOnly failed: %v", err)
	}
	reloaded, err := loaded.NewStoreFromDatabase()
	if err != nil {
		t.Fatalf("NewStoreFromDatabase failed: %v", err)
	}
	if err := dbformat.CompareRoundTripStores(store, reloaded); err != nil {
		t.Fatalf("CompareRoundTripStores failed: %v", err)
	}
}
