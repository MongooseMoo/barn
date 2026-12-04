# Issue 986

## Goal

Reconcile the 17 reported SQLite conformance cases against current source and managed oracle evidence.

## State

Merged #1038 implemented the original 17 probes. Its task note records 26 managed cases on stock and Mongoose Toast using Debian SQLite 3.40.1, and 26 on fixed Barn. Merged #1084 records 1,200 generated programs with one remaining SQLite discrepancy. The recorded stock-oracle examples show both numeric sqlite_limit fields use signed 32-bit conversion before category validation or deciding whether to set a limit. Current Barn still validates the full-width category and branches on the full-width value. A supported follow-up can restore those conversions without changing the SQLite library or its compiled maxima.

## Original rows

Conformance suite PR #253 landed `sqlite_toast_parity.yaml` and `sqlite_execute_int_bind.yaml`. The recorded stock and Mongoose oracle runs included capability_admission. The entries below describe the observed archived contracts and their implementation on master.

| Row | Contract and current implementation |
| --- | --- |
| 1 | Handles restart at one when the handle table becomes empty. The handle order and publication subsystem retain this rule. |
| 2 | Query parses column text as object, integer, float or string according to options. The raw SQLite conversion path handles the reported numeric text, including hexadecimal float spelling. |
| 3 | Execute binds integer parameters via SQLite's signed 32-bit API. The separate suite tests check the returned value and stored value. |
| 4 | Execute binds STR, INT, FLOAT and OBJ. Unsupported MOO value types leave SQLite NULL. |
| 5 | A float limit category yields E_INVARG. |
| 6 | The reported linked Debian Oracle value is 250,000. Barn reports that value but clamps the effective connection limit to its compiled SQLite maximum of 32,766. Other SQLite builds may report different defaults. |
| 7 | LIMIT_LENGTH 3 applies to the in-memory connection and the recorded oversized literal returns a SQLite error. Barn's existing connection limit adapter models the older SQLite library. |
| 8 | Open with zero options suppresses object and type coercion. The suite checks both metadata and returned strings. |
| 9 | Idle interrupt does not cancel the next statement. The raw connection API clears SQLite's interrupt flag when idle. |
| 10 | Three active handles enumerate in newest-first order. The ordered handle list models the recorded linked implementation. |
| 11 | Execute steps only the prepared first statement. |
| 12 | Query and execute both retain INSERT RETURNING rows. |
| 13 | Query collects rows from every statement in order. |
| 14 | Empty execute returns the recorded SQLite error text. |
| 15 | Each SQLite connection registers REGEXP. The original case is matched; this record does not assert error-text parity for other regex patterns. |
| 16 | SQLite REAL values use the SQLite text-conversion precision before returning a MOO float. The suite checks type and precision, and later Barn work preserves the setting on open. |
| 17 | Infinity formats as inf.0 in MOO value output. |

## Decisions and verification

Convert both numeric fields to signed C-int width before applying the existing validation, negative query-only decision and publication/wait logic. Keep named categories and effective library limits. The focused admitted API starts an ordinary in-memory handle, sets the column limit to one, obtains the recorded error from a two-column SELECT, and verifies a wrapped negative value only queries the setting.

Baseline test returned E_INVARG for a wrapped valid category. The fixed test passed ten race-enabled repetitions (`ok github.com/MongooseMoo/barn/builtins 2.124s`). Historical generated outcomes were 1,083 match, 109 diverge and eight unknown; its only classified SQLite discrepancy was the two signed conversions. The later changes cover its minimized inputs through the API. No fresh generated replay was run, and the native SQLite build limit remains different.

## Next step

Publish with Refs #986, and follow exact-head CI. The issue stays open for the real bind-variable limit and a clean generated comparison on the corrected tree.
