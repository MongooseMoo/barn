<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Fix the header payload and timeout bound reported in #1506. | Evidence: Focused curl timeout and ingress encoding regressions passed.
- [ ] Verify all checks for the independent PR.
- [ ] Verify the queue merge and issue closure.

# Barn #1506 curl response headers and timeout

## Goal

Return complete parsed response headers when requested and cap request timeouts at the documented ceiling.

## State

`builtins/curl.go:70-75` only guards conversion overflow, so it accepts timeouts up to the representable whole seconds of a duration. Both pinned Toast source revisions define `CURL_MAX_TIMEOUT` as 300 seconds with a `$server_options.curl_max_timeout` override, rejecting explicit values outside 1 through the maximum before networking. Barn's existing builtin defaults to 5 seconds and returns a map with `status` and binary-encoded `body`. The optional `headers` string is currently only the Content-Type value at `builtins/curl.go:115-121`.

## Decisions and why

Preserve Barn's public map and optional binary-encoded string shape. Serialize each parsed response header as its own line, retain repeated values, and enforce the encoded string quota across the complete string. Clamp the timeout as requested and retain Barn's fallback for nonpositive arguments. Toast's legacy response is a binary string with headers prepended, and its distinct `full` mode returns a map.

## Surprises

The existing ingress tests already pin binary byte escaping and `E_QUOTA` for header encoding. Their assumptions about the payload being only a single header value need to be updated to test complete fields.

## Next step

The focused tests initially reported `curl timeout for 301 seconds = 5m1s` and `curl headers = "text/plain; tag=~7Efoo~09~FF"`. With the fix, the same tests passed with `ok github.com/MongooseMoo/barn/builtins 0.215s`. Publish the independent PR and monitor CI and the merge queue.
