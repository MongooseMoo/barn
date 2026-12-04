# MVCC conflict census

## Goal

Compare the collected conflict census and available workload evidence with issue #266 and address any confirmed production gap.

## Findings

#420 landed typed mismatch records, bounded per-key totals, zero clean-validation allocations, and the real command harness report. #583/#584/#701 added detailed conflict attribution and reporting. The escalation threshold remains 63. #420 explicitly did not validate throughput on its busy host. #583 had unreconciled end-of-command counts in both 16-player measurements. No matching three-run 1/16 idle-host record with the required fixture identity and issue linkage was found.

The tracked report currently divides StaleAtRead by every loss for a property row. Store tracking is sampled when each transaction begins, so the ordinary enable-after-start transition includes losses from transactions without first-read clocks. History may also be unavailable. Those unknown losses dilute the measured share and turn wholly unknown rows into 0.0% in the harness and server report. Carry a coverage count from the existing diagnostic history lookup and divide by classified losses while displaying coverage.

## Verification and scope

Two real transactions begun on opposite sides of the tracking toggle lose on the same property. One is classified as stale when read. The formatter renders 100.0% with 1/2 classified, and renders a wholly unknown row as n/a. Ten focused race repetitions passed: `ok github.com/MongooseMoo/barn/db/store 2.313s`, `ok github.com/MongooseMoo/barn/engine 1.948s`.

The change carries one flag and increments the coverage counter only when recording a losing validation. Commit acceptance and conflict order use their existing conditions. Watch the exact hosted conformance and pinned Elle results. Leave #266 open for the reference workload's idle paired measurement, three valid runs at 1 and 16, and the follow-through on all keys above 5%. The checked-in evidence does not establish those acceptance conditions.
