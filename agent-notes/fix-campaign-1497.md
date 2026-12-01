<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix Barn #1497 | Evidence: TestParseReportsUnknownOption failed with `bad.conf:2: UNKNOWN_OPT must be 0 or 1` before the fix and passed afterward.
- [ ] Publish the PR and verify green CI

# Barn #1497

## Goal

Confirm the config parser defect, deliver the fix by PR, and verify CI.

## State

Server startup loads the configured path through `internal/app/app.go:223`, and `config.LoadFile` passes the source path to `Parse`. In the original parser, `UNKNOWN_OPT = foo` goes through the boolean parser at `config/parser.go:87` before key dispatch at line 92. The expected error identifies the unknown option. The admission option map at line 63 is constructed inside the scan loop.

The only open PR when checked was #1359, which does not touch the parser or its tests.

## Decisions

Keep each boolean destination in the existing key switch, then parse the value and write to the selected field once. Build the six-entry admission map before scanning so it is reused for successive lines.

## Next step

Monitor the PR checks through completion.
