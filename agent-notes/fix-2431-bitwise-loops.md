<!-- codex-stop: 01a29c84-33f3-7111-8ed6-dd807d7915fa -->
- [x] Resolve Barn #2431 in a worktree with regression coverage. | Evidence: TestRegisterBitwise failed for all three operators before the fix. It and TestDerivedMatchesCanonical passed after it.
- [ ] Push and open a PR against master.
- [ ] Verify green checks, merge through the queue and confirm issue closure.

# Goal
Compile counted loops using integer AND, OR and XOR to registers.

# State
The barn-2431 worktree adds AND, OR and XOR to integer dispatch and register compilation.
The regression checks that the batch advances the cursor and writes the signed result.
Canonical comparisons cover tick budgets, checkpoints and a change to a float during iteration.

# Decisions and why
Use the existing integer operations and preserve generic fallback. Shifts are outside #2431.
Use a merge commit through Barn's required queue.

# Surprises
BenchmarkRegisterBitwise on Windows amd64, a=-6 and two million iterations, three loops per sample.
Median milliseconds before (three samples) and after (six samples) were AND 146.03 to 36.23,
OR 144.32 to 36.16, XOR 147.75 to 36.64 and addition 35.23 to 37.51.
These are in-process VM measurements. The small sample does not establish the cause of the change in addition time.

# Next step
Publish against master and follow the PR checks and merge queue.
