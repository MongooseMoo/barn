<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Identify a supported driver build with the same effective variable limit as Toast | Evidence: the upstream generator emitted a CGO-free Linux amd64 build from the pinned source with 250000 as the compile-time limit.
- [x] Verify real bindings and the managed comparison before drafting the production change | Evidence: the prototype returned 7 bound at parameter 250000 and passed the 1024-operation comparison. Production pinning requires a released driver artifact.
- [x] Enumerate and verify all 17 reported SQLite cases | Evidence: stock Toast, Mongoose Toast, and Barn each reported 29 passed and two 32-bit-only skips.
- [x] Identify the remaining effective limit constraint | Evidence: stock Toast accepts parameter 32767, Barn rejects it, and the supported limit API clamps to the compiled maximum of 32766.
- [x] Verify overlap with #2014 and record the handoff | Evidence: #2014 is in the tested base. No code change or production PR needed for the 17 original rows.

## Goal

Resolve #986's SQLite MOO language and value differences.

## State

Independent worktree based on origin/master.

#1038 implements the directed parity cases, with packaged coverage from
suite #253. #1084 sampled 1,200 generated programs and identified signed
`sqlite_limit` arguments as the sole classified SQLite discrepancy. #1644
merged the two signed C-int conversions. #2014 is merged and scopes file
attachments. The original cases use only in-memory handles and do not call
the attachment path. The `modernc.org/sqlite` pin is now 1.63.0 and connection
setup requests 15-digit REAL text, covering the reported rounding behavior.

## Original rows

Both packaged YAML files ran with capability admission on stock Toast,
Mongoose Toast 0ff6fd7, and Barn. Their JUnit files are `.tmp/986/toast.xml`,
`.tmp/986/mongoose-toast.xml`, and `.tmp/986/barn.xml`. All three reported
29 passed and two skipped. The two skips select a 32-bit runtime and the
three tested engines reported 64-bit. The original rows map to passing
cases as follows.

| Row | Packaged case or observed contract |
| --- | --- |
| 1 | `sqlite_handles_restart_at_one_after_every_handle_closes` |
| 2 | `sqlite_query_parses_column_text_into_moo_values` |
| 3 | `sqlite_execute_int_parameter_keeps_low_32_bits` and `sqlite_execute_int_parameter_is_stored_truncated` |
| 4 | `sqlite_execute_binds_only_str_int_float_obj` |
| 5 | `sqlite_limit_float_category_is_invarg` |
| 6 | `sqlite_limit_reports_linked_library_defaults` reports 250000 |
| 7 | `sqlite_limit_length_applies_to_the_connection` |
| 8 | `sqlite_open_options_zero_returns_strings` |
| 9 | `sqlite_interrupt_while_idle_does_not_affect_next_statement` |
| 10 | `sqlite_handles_lists_newest_handle_first` |
| 11 | `sqlite_execute_runs_only_the_first_statement` |
| 12 | `sqlite_returning_rows_come_back_from_query_and_execute` |
| 13 | `sqlite_query_runs_every_statement_and_collects_all_rows` |
| 14 | `sqlite_execute_empty_statement_is_not_an_error_string` |
| 15 | `sqlite_regexp_function_uses_pcre` |
| 16 | `sqlite_real_columns_use_sqlite_fifteen_digit_text` |
| 17 | `sqlite_infinity_prints_as_inf_point_zero` |

## Decisions and why

The separately measured effective variable limit still differs. Both
engines report 250000 and prepare `SELECT typeof(?32766)` successfully.
Stock Toast also returns `{{"null"}}` for `SELECT typeof(?32767)`. Barn
returned `variable number must be between ?1 and ?32766`. The two managed
boundary outputs and their single in-memory input are under `.tmp/986`.

The dependency's generated `lib/sqlite.go` sets
`SQLITE_MAX_VARIABLE_NUMBER = 32766`. `sqlite3_limit` respects this bound.
Changing Barn's displayed default would regress row 6, and raising the
internal connection field would exceed the generated SQLite expression
representation's assumptions. A SQLite build with a matching compiled
limit is required for actual parity on that parameter range. #2014's
attachment and extension restrictions remain in force.

## Next step

Keep #986 open for the actual statement limit and the current-tree
generated acceptance run. The historical #1084 sample is recorded above;
this turn ran the complete directed packaged selection and the bounded
parameter test. No source fix within supported SQLite interfaces was
identified. The evidence can go in the existing issue if publication is
authorized.

## Driver follow-up

SQLite documents `SQLITE_MAX_VARIABLE_NUMBER` as a compile-time bound.
The driver does not expose a runtime option that raises it. Its vendoring
manifest pins `modernc.org/libsqlite3` 1.16.0 and `libsqlite_vec` 0.8.0.
The upstream build path is to pass the C macro in `libsqlite3`'s generator
and have modernc's driver vendor the regenerated, target-specific code.
Barn's executable build continues to require its CGO-free path.

The documented managed runner passed the fresh bounded sample on stock
Toast and Barn. Each reported 19 passed including admission. Sixteen
batches asserted 1,024 exact literal outputs for in-memory prepared and
direct SQL, signed integer bindings, missing bindings, mixed object and
numeric text, REAL rounding and statement order. The seed is a fixed
ordinary SQL matrix rather than the historical unrestricted #980 generator.
The sample and managed XML are in `.tmp/986`. The boundary test confirms
that stock Toast binds value 7 at actual index 250000 and rejects 250001.

The upstream `libsqlite3` generator input patch is committed on local
`barn-sqlite-wide-variables` in `.tmp/986/libsqlite3-build` and exported as
`.tmp/986/libsqlite3-max-variable-number.patch`. The generator produced the
Linux amd64 artifacts with CGO-free flags and the 250000 cap. Compiling Barn
against that target with an isolated module overlay retained the existing
driver and vector extension. The managed run reported 21 passed, covering
capability admission, 1024 generated results, preparing the cutoff and
binding a nonzero value in slot 250000. The focused builtin run returned
`ok` for sqlite-vec and the signed limit conversion. The original managed
selection on the prototype reported 29 passed with the same two 32-bit
skips. Raw evidence is under `.tmp/986`, including `transpile.log`,
`barn-wide.xml`, and `barn-wide-originals.xml`.

## Production handoff

Upstream generator submission draft: **Build SQLite with 250,000 host
parameters**. Set `SQLITE_MAX_VARIABLE_NUMBER` in the ordinary library and
testfixture generation paths, retaining the other flags. The generated
Linux amd64 library accepted and bound parameter 250000 and rejected
250001 through Barn's managed SQLite API.

Barn PR draft after the upstream release: **Match Toast's effective SQLite
parameter limit**. Pin the regenerated driver and its matching libc and
vector dependencies. Add the boundary conformance fixture from
`.tmp/986/cases/sqlite_variable_boundary.yaml`. The verified Linux
prototype reported and accepted 250000, rejected 250001, and passed the
ordinary generated comparison. Refs #986.

The production dependency is still unmodified. The upstream generator
change needs publication and compatible generated packages for the Windows,
Linux, and other active targets before Barn can pin it. The temporary
module path and one-platform output are proof artifacts and must stay out
of the production `go.mod`.
