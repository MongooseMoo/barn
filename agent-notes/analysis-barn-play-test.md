<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Explain the reported first-response gap and the limits of attribution. | Evidence: Reported timings below and the wake, retry and gate paths.
- [x] Trace command ordering and both compatibility gaps and give a repair plan. | Evidence: Barn source, WSL Toast source and read-only Mongoose verb inspection below.

# Goal

Explain Daiverd's 19:36Z play test on the reported Barn revision, with localhost and outbound disabled. Diagnosis only.

# State

The reported command times and counts come from the play-test summary. The original logs are on Daiverd's PC. I read the specified Barn revision and inspected a different local Mongoose dump, mongoose.db.new.2026-12-15T2209, offline. No server was launched. The exact play-test executable, loaded verb bodies, exception frames, command timelines, gate holds, conflict paths, MOO and Go profiles remain unverified.

The reported 600k-tick eval took 4 ms vs 9 ms. First response took 720 vs 200 ms at median and 1900 vs 470 ms at p90. The reported 2.5 ms execution accounts for 0.22% of the 1130 ms for ;1+2 if nested in that interval. The difference includes all other work and waits. About ten missing replies prevent a complete comparison. Windows vs WSL also varies between runs.

# Decisions and why

In the 22:09Z dump, #9655.fire_stats_on = 1. #9655:set_wakeup forks $physics:wake(engine, lifetime). At lines 105–121 wake can suspend between fires, calls fire_transition, then conditionally runs _record_fire. That verb reads this.fire_stats, clears it, updates counts, sums and maxima by verb and kind, and writes back the entire map. Independent engines therefore share one write. Barn can discard and replay a losing attempt (engine/task_attempt.go:277–300,340–354). A fork losing at least 200,000 ticks on an attempt can then acquire the exclusive commit gate (engine/task_runtime.go:52–69 and engine/task_attempt.go:88–103). That can delay unrelated commits. The reported 1,994 conflicts and 213 s of aggregate discarded work do not measure any one command's wait. No per-command causal share is established.

The connection worker processes events in order (server/input_processor.go:640–657). Both do_command and the selected verb can yield control before completion (server/input_login.go:106–109, engine/task_factory.go:186–188, engine/task_runtime.go:539–565,932–935). Resumed commands request background admission with the command flag (engine/admission.go:18–25). In the later dump the builder @go checks current location and calls teleport, which calls moveto before announcing. The delay could precede movement or follow it. The report does not establish a particular suspension or a transport reorder.

# Surprises

The checkpoint parser retains explicitly recycled IDs (db/format/reader_object.go:69–71). NewStoreFromDatabase calls AddRecycledSlot (db/format/reader.go:98–100), which only raises two maxima (db/store/store_core.go:1061–64). VisitRecycledObjects skips nil slots (db/store/store_txn_objects.go:436–38). Both built-ins use that scan (builtins/objects_hierarchy.go:593,629–634). The later dump has 221,529 recycled markers. In that dump #4:@create delegates through player:_create to #63:_create. For an eligible request #63:_recreate returns E_NONE on zero and otherwise calls recreate(potential, what, who). E_NONE selects $quota_utils:bi_create.

WSL stock Toast src/objects.cc:390,502,1268–1307 and src/db_objects.cc:299–309 distinguish append from explicit reuse and enumerate invalid numbers through max_object inclusively. Mongoose Toast src/objects.cc:1311–1314,1337–1341 further excludes WAIF owner and class references from selection (src/waif.cc:46–53). Its append path also avoids such numbers after trimming (src/db_objects.cc:352–362). Daiverd's exact build is unknown. Fix the scan against the committed numbered range, preserving the difference between listing and eligibility. Check after restart, recreation, recycling and reset_max_object, including a WAIF-referenced hole, and verify @create itself against the matching server. Barn's sparse scan test currently excludes a loaded slot (db/store/recycled_scan_test.go:19–27). It must follow the observed contract.

The spellcheck descriptor is unavailable without a provider (builtins/spellcheck.go:3–8). The disabled build returns nil and the enabled build needs cgo, the aspell tag, libaspell and a usable en_US dictionary (builtins/spellcheck_disabled.go:1–5 and spellcheck_aspell.go:1–30). Check binary build metadata and runtime dictionary availability, then exercise #4936:is_word and #22496:valid in the packaged Windows build.

# Next step

On isolated copies of the same checkpoint and task schedule, keep loopback and both outbound restrictions. Compare Barn with fire_stats_on unchanged and disabled only on the second copy. Keep all physics active. Separate startup rearm from settled operation. Match OS and timing windows for a paired engine comparison. Record first response, terminal outcomes, missing writes, physics completion rate and backlog. If statistics dominate, accumulate per engine and aggregate at report time, preserving counts, totals, maxima and reset semantics. Check remaining shared keys and gate waits before choosing a scheduler change.

Use BARN_RUNTIME_DIAGNOSTICS=1 with debug logging and CONFLICT_CENSUS=1 for separate diagnostic runs. Use barn_logs --runtime --command ID and --task ID, task timelines, conflict paths and commit-gate holders. Compare received, dequeued, task_started, suspension, readiness, actual location changes, first_committed_output, first_output and finished for both moves. Correct a premature handoff if the first command had no MOO-visible suspension. For a genuinely suspended task, identify the wake or admission delay. Preserve read() and intentional suspension. Compare uninstrumented timings separately.

Keep the reported tick failures, one seconds failure and unreproduced #13232:settle line 86 E_INVARG separate. In the later dump #9655:rearm_specs scans 0 through max_object at line 6, checks validity, ancestry and property state at line 8 and considers suspension at line 22 based on ticks. Compare actual frames, tick and seconds guard reasons and per-task profiles before changing budgets.
