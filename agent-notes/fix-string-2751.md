<!-- codex-stop: 01a2d56f-ade0-7b81-9457-80e821fc2135 -->
- [x] Identify open string and regexp issues on January 1 and 2 | Evidence: GitHub returned 53 open issues from 07:00 UTC January 1. The 20 in scope are listed below.
- [x] Check the behavior against the managed WSL oracle | Evidence: 10 passed in the packaged set and 23 passed in the additional set, each including admission.
- [ ] Correct and verify each issue
- [ ] Push, open and merge one Barn PR per issue after checks
- [ ] Merge the corresponding regression coverage in moo-conformance-tests

# Goal
Resolve #2736–2743, #2751, #2752, #2754, #2760–2764 and #2766–2769 in isolated worktrees. Q extended the scope to merged PRs in both repositories.

# State
Stock Toast passed all nine packaged regex assertions with admission. The additional cases confirmed that a decoded zero terminates the URL. Test.db is 2035 bytes, SHA-256 1A3F23EBB549E02CCF5341668425118FCDC935B977096ADD87BC2A8EF29D408E.

# Decisions and why
Use independent worktrees from origin/master. Include both decoders and list equality on strings. Compare the reported loop timings separately from functional assertions.

# Surprises
The Windows worktree gitdir is a Windows path. Use Windows Git for repository operations.

# Next step
Unchanged Barn failed nine packaged assertions and fourteen additional assertions. Verify the changes in #2751, #2754, #2764, #2768 and #2769, then continue with the remaining issues.
