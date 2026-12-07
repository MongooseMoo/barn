<!-- codex-stop: 01a24df8-b940-75a3-a493-9e24199ef01b -->
- [x] Establish Toast behavior and fix Barn #1879 | Evidence: `make conformance-toast K=barn1879` reported `3 passed, 14725 deselected` on the stock Debian oracle, including capability admission.
- [x] Verify the regression and prepare the PR draft | Evidence: `go test ./vm -run '^TestDynamicBuiltinNamesFoldASCII$' -count=1` reported `ok github.com/MongooseMoo/barn/vm 0.199s` after failing with eight `E_INVARG` results before the fix.

# Goal

Match Toast builtin name lookup for `function_info()` and `call_function()`.

## State

The issue's Toast run returned `{{"tostr", 0, -1, {}}, "42", #9}` for uppercase introspection, uppercase dispatch, and mixed-case `max_object`. The Debian oracle source confirms that both builtins resolve through `number_func_by_name`. The managed Toast run also covered nested dynamic `eval`, unknown names, argument types, and arity.

## Decisions and why

Reuse `types.FoldASCII` for named introspection and dispatch after an exact registry lookup. Named `function_info` returns the registered canonical name. Dynamic invocation uses the resolved builtin ID, preserving argument validation, continuations and the canonical `max_object` conversion. The existing lowercase `function_info` benchmark across five samples measured 93.60–94.75 ns/op before and 93.72–95.60 ns/op after, with `0 B/op` and `0 allocs/op` throughout.

## Surprises

The VM regression sets the task programmer so nested `eval` exercises dispatch with programmer permissions. It also rejects a Kelvin sign in `ticks_left` to distinguish ASCII folding from Unicode folding.

## Next step

Parent agent publishes the branch and handles queue entry.

## PR draft

**Title:** Match builtin names case-insensitively in dynamic calls

`function_info()` and `call_function()` resolve builtin names using ASCII case folding. Introspection reports the registered lowercase name, and dynamic calls use the same dispatch and validation as lowercase names.

The managed Toast oracle passed both focused cases and capability admission. The Barn VM regression covers the issue's three inputs, nested `eval`, ASCII-only matching, and target argument errors. The lowercase `function_info` benchmark remained allocation-free.

Closes #1879.
