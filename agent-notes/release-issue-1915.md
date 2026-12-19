# Release issue 1915: curl() return shape, errors, timeouts, options map

## Goal

Fix MongooseMoo/barn#1915 before v1.0.0: legacy curl() returned a map, errors
were returned as ["error" -> msg], invalid timeouts were clamped, and an options
map was treated as a truthy include-headers flag.

## State

Nothing of the bug remains on master (dcc15779 at the time of checking). Merged
#2085 fixed all four points. No Barn source change was made. Eight
Toast-passing conformance tests were added on suite branch
`release/barn-issue-1915` (worktree C:/Users/Q/barn-work/suite-barn-issue-1915,
file src/moo_conformance/_tests/builtins/url_curl.yaml); they pass on Barn.

## Findings (origin/master, cited file:line)

1. Legacy return shape: builtins/curl.go:236 returns the encoded body string
   (headers + body when include_headers is truthy); the map is built only when
   `opts.full` is set. Toast src/curl.cc:600-619 (origin/master 33335fa and the
   pinned oracle commit 03af4fa, identical file) does the same.
2. Error reporting: the issue's claim that Toast raises is wrong. Toast's
   worker calls make_error_map (src/curl.cc:579-594), which builds
   ["error" -> ERR, "message" -> STR] (src/background.cc:97-112); the resumed
   task raises only when the resume value is TYPE_ERR
   (src/execute.cc resume_from_previous_vm), so a map is returned, not raised.
   Barn: builtins/curl.go:306 curlErrorMap builds the same two-key map with a
   typed error code; curl.go:167 and curl.go:313 use E_INVARG / E_INTRPT.
   Synchronous argument errors raise in both (curl_options.go:36-55, 67-176;
   Toast curl.cc:673-740).
3. Timeouts: builtins/curl_options.go:29-30 read curl_max_timeout/curl_timeout;
   :50-52 raise E_INVARG for <1 or >max (Toast curl.cc:729-737); map form :111-113.
4. Options map: builtins/curl_options.go:36-42 detects TYPE_MAP and rejects a
   third argument (Toast curl.cc:671-680); readMap parses every Toast option.

## Evidence

- Managed WSL Toast (/root/src/toaststunt/build-release/moo, HEAD
  03af4fa2b53b418999f03566b646ee42bc7ea647), selection
  `capability_admission or (curl_ or url_)`: `70 passed, 14873 deselected in
  15.23s`, capability_admission PASSED, all eight new cases PASSED.
- Managed Barn (linux build of this worktree, profile barn-linux-testdb-outbound-on),
  same selection: `70 passed, 14873 deselected in 13.66s`, admission and all
  eight new cases PASSED.
- `go test ./builtins -run Curl -count=1`: 11 curl tests PASS, `ok
  github.com/MongooseMoo/barn/builtins 0.322s`.

## Decisions and why

- No Barn change: every point is fixed on master and the Toast oracle agrees.
- Added conformance coverage because the suite on origin/main only checked
  `typeof(result) == MAP` for transfer failures and had no timeout-range or
  options-map test; Go tests alone do not pin cross-engine behaviour.
- Tests use ftp://example.invalid/ so no network traffic or DNS is needed
  (Toast rejects the protocol in libcurl, Barn before dialing).

## Surprises

- Running the suite from /mnt/c hung in a 9p lookup (process in D state,
  stack p9_client_rpc / v9fs_vfs_lookup); other agents' managed runs were stuck
  the same way. Copying the suite and profiles to /root/rel1915 in WSL and
  running from there worked. I killed only my own hung processes.
- Remaining non-issue divergences (not in #1915's scope): Barn caps
  curl_max_response_bytes at 1 MiB where Toast's ceiling is 256 MiB with a
  10 MiB default (deliberate Barn ceiling recorded in #2085); with outbound
  networking off Barn returns plain E_PERM where Toast raises E_PERM with the
  message "Outbound network connections are disabled." (curl.go:27 vs
  Toast curl.cc:640-643).

## Next step

Push the suite branch and open its PR, then close #1915 (needs the lead's order).

## PR draft

Suite PR (moo-conformance-tests), title: **Pin curl() timeout, options-map and
error-map behaviour**

Adds eight curl() cases to builtins/url_curl.yaml: positional timeouts of 0 and
301 raise E_INVARG; an options map with a third argument, an unknown option, an
out-of-range "timeout" option, and "include_headers" with "full" raise E_INVARG;
a transfer failure (unsupported ftp protocol) returns
["error" -> E_INVARG, "message" -> STR] in both the legacy and options-map forms.
Checked on the managed WSL Toast oracle (03af4fa, 70 passed with capability
admission) and on Barn master (70 passed).

Fixes MongooseMoo/barn#1915
