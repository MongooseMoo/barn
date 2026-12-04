<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm parser and managed-oracle evidence | Evidence: prior managed scratch probe and focused baseline test
- [x] Fix and verify parser behavior | Evidence: focused parser tests passed twenty repeats
- [x] Prepare publication draft | Evidence: `G:/barn-sol-campaign/evidence/issue-1424/pr-body.md`
- [ ] Verify hosted CI and integration

# Issue 1424

## Goal

Match Toast's trailing-comma behavior for both verb-call forms.

## State

The recorded managed WSL Toast `set_verb_code` probe in `agent-notes/fix-parser-toast-accepted-syntax.md` rejects both `o:f(1,)` and `$f(1,)` as syntax errors. The focused Barn test built a program without diagnostics for both, as well as calls using dynamic verb names and trailing commas after a splice. The dollar and colon branches in `parser/parser.go` independently consumed a comma and then stopped their loops when the next token was `)`.

## Decisions and why

Share the existing verb-argument parser between dollar and colon syntax, including computed names, and report the trailing comma at the closing parenthesis. Preserve empty, single, multiple, and splice argument lists. Builtin parsing already rejects the comma, so its parser and admission diagnostics stay on the existing path.

## Surprises

All nine invalid inputs failed to produce an expected diagnostic before the fix. The amended parser tests passed twenty repeats (`ok github.com/MongooseMoo/barn/parser 0.194s`). Open #1595 changes brace lookahead earlier in `ParseExpression`; it does not affect argument parsing.

## Next step

Publish the checked patch and follow hosted checks.
