<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Identify distinct ordinary operations and check Toast error order | Evidence: all three reports share one input, and managed Toast passed four reduced cases plus admission.
- [x] Verify Barn and resolve remaining mismatch | Evidence: historical Barn produced E_TYPE for the nested case, current Barn passed all five managed cases and the focused VM race selector.
- [x] Draft the handoff | Evidence: the regression and closing reference are recorded below.

## Goal

Resolve the range and type error precedence reported in #973.

## Findings

The issue body and both comments report the same typed outcome and attach the
same ordinary source input (`02e98f4e45e25e3b…`) from three revisions. The
relevant shape is a map range assignment with a bound that assigns into that
same map, nested in an enclosing assignment whose key expression is the
range assignment. A key inserted when evaluating the bound is missing from
the previously evaluated base map. Resolving that range fails before its
result can become the enclosing index key.

The managed Toast oracle returned `5 passed, 2 deselected`, including
capability admission. The reduced nested case returned the full `E_RANGE`
payload. The oracle also confirmed `E_TYPE` when the replacement has the
wrong type and succeeded when both original range bounds already exist.

#1130 changed the compiler to retain an assignment's collection base when
an index, range bound or right-hand side can assign the base variable.
The original revision passed only the collection target to
`prepareCollectionBase`, so range assignment could use the updated local.
The focused managed comparison uses the same benign programs on the
original and current revisions. The archived generated program is outside
the verification run.

The historical build from the first report returned `["x" -> 5]` for the
standalone range case and `{E_TYPE, "Type mismatch", 0}` for the enclosing
assignment case. Its managed run reported `2 failed, 3 passed`. Current
Barn and Toast both returned `{E_RANGE, "Range error", 0}` for both cases
and passed the two controls (`5 passed, 2 deselected` in each managed run).
The three-run VM race selector returned `ok github.com/MongooseMoo/barn/vm
3.013s`. The new cases extend the existing collection-base regression.
Production lowering already includes #1130. Managed reports are in
`.tmp/conformance`.

## Pull request draft

**Verify map range errors when a bound updates the target**

Cover the map range assignment behind #973, including the enclosing index
assignment and the case where both bounds already exist. The historical
Barn revision returned `E_TYPE` in the enclosing assignment, while managed
Toast and current Barn both returned `E_RANGE` with the same payload.
Managed capability admission and the focused VM race tests passed.

Closes #973.
