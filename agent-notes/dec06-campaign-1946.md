<!-- codex-stop: 01a24dd8-514c-7e63-9448-3449c08e3a3c -->
- [x] Reproduce and fix #1946 with focused coverage | Evidence: `--- PASS: TestSubstituteMultibyteSubject (0.00s)` and `SubstituteLiteral/32768` at 270408 before and 72 after B/op.
- [x] Prepare the implementation and PR draft | Evidence: production and test changes in `builtins/strings.go` and `builtins/strings_test.go`, with draft below.

# Goal
Fix multibyte literal substitution in Barn issue #1946.

# State

`builtinSubstitute` formerly indexed the full subject before checking capture ranges or reading the template. It now reads the cached character count for eager validation and builds one character view on the first nonempty capture extraction.

# Decisions and why

Keep character positions, all nine marker checks, template expansion order, and byte quota checks in the existing path. A zero-width capture and the unused marker both produce an empty string without indexing the subject.

# Surprises

A ninth capture ending at character position four is invalid for `é猫x` even though it falls within the subject's byte length. The focused test exercises that case using a literal template.

# Next step

The campaign coordinator publishes and queues the PR. The draft follows.

# PR draft

## Defer character indexing in `substitute()`

`substitute()` uses the match subject's cached character count to validate every range. It builds a character index only when the template extracts a nonempty capture and reuses it for subsequent captures in the same call.

The focused test covers literal text, escaped percent signs, repeated multibyte captures, zero-width and unused captures, and rejection of a malformed unused ninth range.

Windows/amd64, Go 1.27.1, Ryzen 9 5950X, ten 100 ms samples per side at `-cpu 1`. Each iteration substitutes `OK` using a reused `match(subject, "^.")` result and checks the output.

| Subject bytes | Before ns/op | After ns/op | Before B/op | After B/op |
| ---: | ---: | ---: | ---: | ---: |
| 64 | 758.0 | 276.9 | 648 | 72 |
| 4,096 | 26,851.5 | 263.2 | 41,032 | 72 |
| 32,768 | 195,090.5 | 260.3 | 270,408 | 72 |

`go test ./builtins -run '^TestSubstituteMultibyteSubject$' -v -bench '^BenchmarkSubstituteLiteral$' -benchmem -benchtime 100ms -count 10 -cpu 1` passed.

Closes #1946
