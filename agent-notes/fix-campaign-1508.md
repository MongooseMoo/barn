<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the reported regex parsing and recursion issues. | Evidence: three benign cases and capability admission passed on managed Toast; the corresponding Barn regressions reproduced the wrong results before the fix and passed after. Source inspection confirms both recursive passes reject a group before exceeding the documented limit.
- [ ] Verify the independent PR's green checks.
- [ ] Verify two-parent queue integration and issue closure.

# Barn #1508 PCRE syntax parsing

## Goal

Correct capture metadata for literal quotes and extended comments, preserve pattern backslashes in substitutions, and bound the recursive width scanner.

## State

`cachedPCREPattern` formerly validated with `checkPCRELookbehinds` (`builtins/regexcache.go:115`) and derived capture keys from the separate `pcreCaptureGroups` scan (line 122). The capture scan skipped only one byte after a backslash and never tracked extended-mode comments. The width scanner understood those contexts but recursively entered groups without a bound (`builtins/pcre_lookbehind.go:405`). `readDelimited` (`builtins/pcre.go:532`) collapsed a doubled pattern backslash before regexp compilation. The vendored pcrs source strips the delimiter escape but retains escaped backslashes in the pattern token. Existing regexp2 did not interpret the quote marker as quoting, so the width pass now emits explicitly escaped literals for compilation.

## Decisions and why

Derive capture metadata from the existing scanner, retaining option scope. Use the [documented PCRE2 default nesting bound](https://pcre.org/current/doc/html/pcre2api.html). Preserve pattern escapes and the replacement template's existing backslash handling. The recursion bound was verified by source inspection. The three-case temporary Toast probe ran with capability admission and was removed from the suite checkout afterward.

## Next step

Open the PR and watch the exact head through CI.
