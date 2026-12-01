<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1480 and record its disposition. | Evidence: AST lookup allocations fell from two to one per operation. Cold parse_ast fell from 2,400 to 1,987 allocations per operation. Case and cold/warm result tests passed.
- [ ] Follow the fix through checks, merge, and issue closure.

# Reuse AST lookups and parsed programs

`validate_ast` and `unparse_ast` call `astFind` per node field. It first applies `MapGet` and then allocates a key slice to enforce exact case. The existing case-sensitive lookup can do this without materializing the slice. `parse_ast` and `set_verb_code` first compile source and then reparse it to obtain the syntax tree. On a cache miss compilation already parsed the same source. Share the parsed tree with lowering while retaining the bytecode cache, formatting, and diagnostics.

`ParseValidatedMOO` returns the parsed tree after obtaining the validated bytecode through the existing compiler cache. On a miss lowering uses that tree. `verb_ast` retains its parser-only behavior for stored text. `set_verb_code` still attempts the same semicolon normalization and stores canonical formatting.

In three local synthetic samples, the AST field benchmark fell from 240–280 ns, 144 B and 2 allocations per operation to 145–173 ns, 64 B and 1 allocation. The cold `parse_ast` benchmark fell from 402–450 μs and 2,400 allocations to 298–336 μs and 1,987 allocations. These benchmarks do not measure server-wide responsiveness.
