<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1465 and measure the focused change. | Evidence: Lowercase identifiers went from 1 to 0 allocations and ordinary strings from 3 to 1. The escaped control retained 3 allocations and all focused behavior checks passed.
- [ ] Follow the fix through checks, merge, and issue closure.

# Investigate Barn issue 1465

`Lexer.readIdentifier` uppercases every identifier before checking the error-name table, although every error name starts with E_. `Lexer.readString` first builds an independent byte slice byte by byte, then copies it into a string. The retained decoded value flows into `ir.LiteralExpr` and bytecode `types.NewStr`, which stores its string argument by reference. Use one owned copy for an ordinary string literal so a small constant cannot pin the complete joined source. Decode escaped literals lazily and keep token positions and diagnostics unchanged.

`strings.IndexAny` recognizes an ordinary literal before the escaped decoder is needed. The decoder is unchanged for escapes or invalid input. The retention test checks that the decoded bytes do not overlap the raw source. A second test checks empty, Unicode and escaped strings and the following token's source offset.

Three 350 ms local runs of `BenchmarkLexerTokenAllocation` measured 235–239 ns and 24 B per lowercase identifier before, versus 108–110 ns and 0 B after. The unescaped literal went from 840–850 ns and 304 B to 379–417 ns and 112 B. Escaped strings stayed at 320 B and three allocations, with local samples of 920–978 ns before and 813–881 ns after. These are per-token microbenchmarks.
