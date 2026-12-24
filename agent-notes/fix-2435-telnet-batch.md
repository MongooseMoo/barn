<!-- codex-stop: 01a2a9d1-0b16-7020-b7be-08c79039d930 -->
- [x] Verify the reported bytes on managed WSL Toast. | Evidence: Both stock builds returned xy, z and end followed by one combined telnet callback.
- [x] Reproduce #2435, fix it and verify the regression. | Evidence: Master delivered two callbacks before the corresponding text. Managed admission and replay passed with the fix. Focused Go tests covered split commands, no newline, connection moves, binary transitions and TCP fuzz seeds.
- [ ] Push and open a separate PR for #2435.

# Goal
Deliver completed telnet commands together after text lines from the same read.

# State
server/transport.go:246,256,274 returned each command immediately. Each completion now appends to one binary string and the reader emits it when the current read is exhausted.

# Decisions and why
Keep partial commands separate. Carry pending callbacks through connection moves and deliver them before waiting for a new binary read. Compare text and command streams across different read boundaries and assert exact order for fixed reads.

# Surprises
The local Debian disk was unavailable. Use Debian on Hylozoist with the stock oracle.

# Next step
Open the independent PR against master and follow its checks.
