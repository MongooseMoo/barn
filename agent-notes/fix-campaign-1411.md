<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify eval frame admission and native errors in source. | Evidence: vm/registry.go pushEval omits checkFrameLimit, which vm/op_verb.go runs before allocation or context changes.
- [x] Confirm normal eval behavior and draft a scoped repair. | Evidence: TestSingleEvalUsesNormalFrameLifecycle PASS, vm package 0.765s.
- [ ] Verify published hosted CI.

# Barn issue 1411

## Goal

Apply the existing frame admission contract consistently to eval.

## State and decisions

The running VM supplies pushEval to the eval builtin. The constructor at vm/registry.go creates locals and updates the activation and context directly. Both VM verb constructors check the shared admission helper at vm/vm.go before modifying caller state. That helper supplies E_MAXREC and the native frame-depth reason. Reject admission before constructing or mutating the eval frame and preserve the reason through the existing builtin result path. The standalone tool constructor is a fresh VM and is unchanged. The adjacent open #1559 touches eval source assembly.

The pinned stock implementation uses the same activation push for eval and reports E_MAXREC if admission is refused. The test uses the fixture's existing programmer; its initial setup left the programmer unset and received E_PERM.
