<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix the raw argument boundary for escaped or quoted verbs. | Evidence: both report inputs failed before and passed with ordinary and shorthand controls.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1421

## Goal

Make the parsed command's argstr start after the raw verb token.

## State

The normal server command path calls `command.ParsePlayerCommand` and then
`ParseCommand`. It decodes the verb but uses the decoded byte length as
an offset into the original line. That offset can fall on an escaped or
quoted space inside the verb, making the following text part of argstr.

Pinned ToastStunt `src/parse_cmd.cc` scans the original command while
tracking quote and escape state before deriving argstr. Have Barn's
tokenizer retain the raw end of its first emitted word. Keep its existing
word grammar and the special command prefixes.

## Verification

The report inputs produced `c d` and `" c` on the old Go path. Their
argstr values are now `d` and `c`. The same table checks an escaped raw
argument, a quoted multiword object, preposition matching, and all three
shorthand prefixes. The focused Go test passed all eight cases.

## Next step

Hand the branch and draft to the campaign publisher and monitor CI.
