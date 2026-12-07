<!-- codex-stop: 01a24dbb-3c40-7e51-8ded-1d761d9b8d03 -->
- [x] Verify documented oracle behavior | Evidence: managed WSL ToastStunt reported 4 passed, 24 deselected.
- [x] Implement and verify listener timeout behavior | Evidence: managed Barn went from 1 failed, 1 passed to 4 passed, 24 deselected. Focused Go tests reported ok github.com/MongooseMoo/barn/server 0.480s.
- [x] Draft PR body | Evidence: closing references and verification below.
- [ ] Verify published PR-head checks

# Goal

Resolve listener timeout semantics for Barn #1952 and #1955.

# State

GitHub returned identical titles and bodies for both reports. The managed WSL
ToastStunt oracle uses the disposable copy of the suite's 2035-byte Test.db,
SHA-256 `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e`.

# Decisions

ToastStunt looks for the listener's `server_options` property and only looks
on the system object when that property is absent. Its message helper accepts
strings and the string entries of lists. The timeout notifier runs while the
connection is still open, before the optional system message.

# Surprises

The red Barn candidate passed capability admission and returned no lines where
ToastStunt produced the notifier line and two custom banner lines. JUnit
evidence is available in Debian at `/tmp/dec06-1952-toast.xml`,
`/tmp/dec06-1952-barn-before.xml`, and `/tmp/dec06-1952-barn-after.xml`.
The focused managed scenario is in `.tmp/dec06-1952-oracle.yaml` locally.
Go regressions exercise the server paths without depending on wall-clock sleeps.

# Next step

Parent agent publishes the commit and supplies the PR for check monitoring.

# Draft PR body

Closes #1952.
Closes #1955.

Read the unauthenticated login timeout from the connection's listener options.
A present zero, negative, or non-integer value disables the login deadline.
Run the disconnect notifier before the optional timeout banner. Honor
`print-messages`, `timeout_msg`, and `recycle_msg` using the same disconnect
message handling as boot.

The focused managed suite passed on ToastStunt and on Barn after the change,
with four passing tests on each, including capability admission. Focused Go
tests exercised the listener deadline, message fallback and suppression,
notifier order, and boot and recycle output deadlines.
