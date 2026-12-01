<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Correlate the original and repeated recorded ToastDifferential cases. | Evidence: issue report digests, archived raw F05666 records and #1182's exact safe probe.
- [x] Verify the ordinary value or error semantics and draft the result. | Evidence: TestEvalCreateRequiresObjectParent verifies the exact error and valid numbered parent behavior.
- [ ] Monitor published hosted CI.

# Barn issue 1146

Identify why the original comparison produced E_TYPE in Toast and 0 in Barn.

The body and all nine automated repeats identify the same input digest.
The original artifact 14978085918 associates that digest with F05666.
Its raw transcripts confirm Toast raised E_TYPE and Barn returned 0.
The compound program was not executed.

Both parsers interpret the initial integer's low 64 bits as -1, and the
catch expression yields that integer. The first create call therefore
tests a non-object parent before consulting owner #-2. Merged #1182
recorded the oracle's exact ordinary `create(-1, #-2)` result (E_TYPE)
and identified this issue as related. It fixed handling of invalid owners,
so current Barn's permissive parent branch now reaches E_INVARG, while
Toast still rejects the integer parent first. The specification requires
numbered object parents and the Toast source checks that type first.

The focused probe reproduced E_INVARG for `create(-1, #-2)` and a
successful object creation for `create(-1)`. With integer parent
coercion removed, both give E_TYPE, as does a parent list containing an
integer. `create(#-1)` still returns a numbered object. Four focused
cases pass (`dbtool 0.199s`). Existing unrelated test setups now use the
numbered #-1 sentinel to create a parentless object.
