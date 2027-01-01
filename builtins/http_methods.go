package builtins

import "strings"

// The methods accepted by the stock Toast HTTP parser (http_parser.h).
func validHTTPMethod(method []byte, partial bool) bool {
	for _, name := range [...]string{
		"DELETE", "GET", "HEAD", "POST", "PUT", "CONNECT", "OPTIONS", "TRACE",
		"COPY", "LOCK", "MKCOL", "MOVE", "PROPFIND", "PROPPATCH", "UNLOCK",
		"REPORT", "MKACTIVITY", "CHECKOUT", "MERGE", "M-SEARCH", "NOTIFY",
		"SUBSCRIBE", "UNSUBSCRIBE", "PATCH",
	} {
		if (partial || len(method) == len(name)) && strings.HasPrefix(name, string(method)) {
			return true
		}
	}
	return false
}
