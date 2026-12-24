<!-- codex-stop: 01a2a9d1-0b16-7020-b7be-08c79039d930 -->
- [x] Verify the reported bytes on managed WSL Toast. | Evidence: Both stock versions passed the replay expecting look me, c and x.
- [x] Reproduce #2434, fix it and verify the regression. | Evidence: The same managed case returned lookk hereme, abc and x on master. The fix passed admission and the replay, plus focused Go tests for split UTF-8, malformed input, binary chunks and line limits.
- [x] Push and open a separate PR for #2434. | Evidence: https://github.com/MongooseMoo/barn/pull/2585

# Goal
Erase the last UTF-8 character on backspace or delete in text input and preserve binary input.

# State
server/transport.go:224 dropped both editing bytes. The normal text state now removes one rune for either byte.

# Decisions and why
A byte buffer allows truncation in place. A binary read keeps the pending text prefix and escapes only the new bytes.

# Surprises
The local Debian disk was unavailable. Use Debian on Hylozoist with the stock oracle.

# Next step
Follow the checks on PR #2585. Merge is outside this task.
