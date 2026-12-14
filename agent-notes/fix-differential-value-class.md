# fix/differential-value-class

## Goal

Split the Toast differential's "toast value / barn value" divergence class by
the builtin or operator that produced the differing value (Q's decision: "By
last builtin/opcode"), so new wrong-value bugs get their own issue and repair
instead of a comment on #1144.

## State

Done and committed on this branch; not pushed (the lead pushes).

- `cmd/moo-fuzz-source --attribute` (cmd/moo-fuzz-source/attribute.go): reads
  `{"source", "toast", "barn"}` JSON lines, prints `{"producer"}` per line.
- `scripts/fuzz_differential.py`: `divergence_class()` and `value_producers()`;
  the report's `- signature:` line is now
  `toast value / barn value from <producer>` for value/value divergences.
  raised/compile classes are unchanged. Only class computation was touched
  (fix/differential-barn-abort edits the ABORTED handling and crash rows).
- The reflection walk `builtinCalls` used is now the shared `walk` in
  cmd/moo-fuzz-source/main.go, also used by `returnExprs`.

## Decisions and why

- Static attribution from the parsed source, guided by both printed values,
  not Barn tracing. The probe line is the same on both lanes, so a Barn trace
  would describe only Barn's path, and the VM tracks no value provenance; this
  needs no VM change, is deterministic (source text plus two printed values),
  and treats both engines' outputs alike. Barn's parser is the one owner of
  MOO syntax, used through moo-fuzz-source as `--builtins` already is.
- Algorithm (valueProducer): parse both values as MOO literals; the differing
  path is the 1-based positions of the first differing element, descending
  while both are lists of one length. Candidates are every return expression
  outside fork bodies (bare return = literal 0) whose literal parts agree with
  both values. Each candidate is followed down the path through list
  constructors without splices; where it stops, the builtin (`name()`) or
  operator (ir operator names: add, index, conditional, verb call, variable,
  list, map, ...) is named. An index or range whose base is a builtin call
  names it too (`index of callers()`).
- Fallback key `unattributed`: no candidate agrees with both values (the
  engines took different paths, or the return is a literal) or the surviving
  candidates name different producers. A value that does not parse rules no
  candidate out and leaves the path at the whole value.
- Non-finite floats: both engines print `inf.0`, `-inf.0`, `nan.0`, `-nan.0`
  (internal/floattext), which is not MOO syntax; outside strings they are read
  as reserved identifiers that compare by spelling. Without this F06979 (its
  sqllog holds `1e300 * 1e10`, a fixed sqlite generator statement) fell to the
  whole-value key `list`.
- raised/compile classes keep their format: a raised class already splits by
  error code, and its producer is the raising site, not a returned value.

## Evidence

Rerun on the 16 value/value programs of run 48941805156 (artifact
`fuzz-failure-ToastDifferential`, sources rewritten as Go string corpus files,
each checked to decode to the original source):

```
uv run --no-project --python 3.12 python scripts/fuzz_differential.py <16-program corpus> --out <dir>
- outcome: divergence; partial coverage: False
- programs loaded: 16; eligible: 16; completed comparisons: 16
- results: {"divergence": 16}
     14 - signature: toast value / barn value from function_info()
      1 - signature: toast value / barn value from callers()
      1 - signature: toast value / barn value from index
```

fuzz_report.report() over that report gives three findings with three
signatures (first inputs F02688, F05098, F05167). F05167 is
`return {"raise", sqle[1], sqllog};` with E_FLOAT vs E_TYPE: the producer is
the index of the caught error, as specified.

## Effect on #1144

#1144's marker is sha256("ToastDifferential|divergence|toast value / barn
value") = 82a99d91...; no report emits that class any more, so #1144 gets no
further comments. It stays open as it is (Q: it does NOT get the
fuzz-explained label). The next nightly opens one new issue per producer
(function_info(), callers(), index, ...) and dispatches each one's repair.

## Surprises

- Full `python -m unittest discover -s scripts` on Windows: 892 tests, 18
  failures and 54 errors, all in modules that import none of the changed files
  (test_mongoose_barn_process, test_cross_engine_checkpoint,
  test_mongoose_error_capture, test_jepsen_checkpoint, test_bench_players,
  and two import errors on Unix-only `pwd`). The modules that use the changed
  code (test_fuzz_differential, test_fuzz_report, test_fuzz_builtin_census,
  test_toast_reads_barn_db): 129 tests OK. That those failures also happen on
  master on Windows is UNVERIFIED (not run).

## Next step

Lead pushes and opens the PR; CI (Linux) runs the full scripts suite.
