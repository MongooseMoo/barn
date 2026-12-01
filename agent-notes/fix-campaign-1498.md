<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1498 and record its disposition. | Evidence: TestCheckArgsUsesCanonicalBoundVariable reproduced and then passed after canonicalizing bound keys.
- [ ] Follow the fix through checks, merge, and issue closure.

# Investigate Barn issue 1498

`compileProgram` records variables assigned by completed top-level statements via `compiler/lower.go:133`. `noteBound` stores source spelling, and `compiler/lower_expressions.go:634` looks up the later spelling directly. `compileCallArgs` then emits `CHECK_ARGS` before a mixed-case read that already shares a VM variable slot with the assignment. Bound-variable tracking should use the same canonical key as slot resolution, while an unbound argument must keep the check.

`go test ./compiler -run '^TestCheckArgsUsesCanonicalBoundVariable$' -count=1` initially reported `CHECK_ARGS present = true, want false` for `x = 1; return min(1, 2, X);`. It passed after using `canonicalIdentifier` for storage and lookup. The same-spelling control still omits the check and the unbound control still emits it.
