<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Match the reported saved/restored frame difference to current source and merged fixes. | Evidence: reported 18 versus 60 through 25, independent fixture 10 versus 25, 20 and 15, and the traced live and restored header producers.
- [x] Verify the issue-specific outcome and draft the repair or disposition. | Evidence: focused engine and VM tests and G:/barn-sol-campaign/pr-1354-body.md.
- [ ] Monitor published hosted CI.

# Barn issue 1354

Compare saved and restored exception state across the two reported execution paths.

Both reported executions raise the same E_TYPE with the same message and
activation fields except the line. The uninterrupted line is always 18.
The checkpointed lines descend from 60 to 25 in steps of seven as each
queued child crosses a different number of checkpoints. The last report
still shows the difference after the already-merged queued-fork first-line
and normalized source changes. A single-checkpoint regression for an
ordinary queued fork already exists. The next check isolates repeated
queued saves from native suspended activation rebuild.

An independent source-level fixture schedules three simple child tasks. The
uninterrupted E_TYPE line is 10, and after checkpoint the lines are 25, 20
and 15. The test reproduces the report's additive drift with a smaller
per-save offset.

The live fork descriptor reports the line at the first bytecode instruction
even though the writer saves the whole unparsed body. A leading try can emit
computed except code first, so this line is later than the listing's first
statement. A restored queued task is shifted by its header's line on load,
then re-emits the shifted first instruction as the header on its next save.
The original traceback stays correct while every save adds the same offset.

The pinned Toast source writes the line returned for fork vector PC 0 and
reads it as the source program's first line. Toast lowers except codes
before TRY_EXCEPT and decompiles the PC through the appropriate handler.
Live comparison is blocked by `execvpe(/bin/true) failed: I/O error` in
the canonical Debian WSL environment. The Barn regression tests an internal
before/after invariant without asserting Toast's result.

New Barn forks now supply the source-body opening line to the queued
checkpoint. The engine carries the original header line on a restored
fork and uses that value when re-saving. The fallback for a manually
constructed program/descriptor without explicit source metadata stays
the same.

Both focused tests passed: the three-sibling repeated-checkpoint case
(`vm 0.647s`) and the production loader's preservation of saved lines 1
and 17 when the first instruction is on an except line (`engine 0.265s`).
Potential overlap: #1596 changes how checkpoint task activations restore
their receiver, and #1621 adds typed suspended-frame caller values.
The open line-number change #1559 uses the same line table but changes
the lookup implementation. None addresses the queued header origin.
Published as PR #1626. Synthetic merges with #1559, #1596 and #1621
each exited zero. The compiler numbers the parsed statement tree
before bytecode generation; the checkpoint source is an unparse of the
same fork-body statement tree. The fork opcode's last byte therefore
uses the canonical fork header line even when the body shares the
physical line or a leading comment shifts physical lines. Nested fork
bodies inherit the parent program's line table. Focused checks now span
same-line source, leading comments and blank lines, and a nested fork
produced by a restored parent.
