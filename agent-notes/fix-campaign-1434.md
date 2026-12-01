<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair missing builtin quota enforcement and the URL arity inconsistency. | Evidence: seven bounded quota cases return the configured failures and pass at the exact limit.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1434

## Goal

Apply Barn's configured size quotas to the affected builtin results.

## State

The registered `strtr` can append Unicode output without checking its string
quota. `url_encode` percent-encodes without checking its result, and its
leaf has a two-argument branch that the one-argument registered descriptor
never admits. The pinned ToastStunt source (`src/curl.cc`, database
compatibility reference) registers exactly one string argument. Keep that
argument contract and remove the dead branch.

`parse_ast` and `verb_ast` return a list of nested AST maps, and
`unparse_ast` returns formatted lines. Their success paths admit values
without checking task-visible list, map or string quotas. Reuse Barn's
existing recursive output-size checks and catchable/noncatchable result.
Leave syntax errors and verb permission checks on their existing paths.

Open PR #1574 changes the translation lookup before the output writes.
The quota checks merge cleanly with that lookup change. Open PR #1560
changes AST construction and the calls inside `parse_ast`. Place the AST
quota check in the builtin registration wrapper to leave those parser
call sites available for #1560.

## Verification

The focused test uses a Unicode replacement, short URL text, and
`return 1;` source and verb fixtures. All seven over-limit cases originally
returned success. With the change they return catchable `E_QUOTA` or the
noncatchable seconds-budget abort, and each accepts its exact limit.
The registered URL builtin still rejects a second argument with `E_ARGS`.
String expansion is checked before writing the expanded output. AST results
use the existing nested-value quota at the builtin return boundary.

## Next step

PR #1586 is open. Verify merge compatibility with the revised quota
placement and monitor the current revision's checks.
