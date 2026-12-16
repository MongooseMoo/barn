<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [ ] Trace command movement, shared simulation work, tick exhaustion and repeated work through the owning live Mongoose verbs. Apply and verify fixes through the local MCP.
- [x] Investigate scheduling, serial publication and VM cost with profiles and measure the complementary changes. | Evidence: PR #2296 command environment 138.67 to 131.22 ms. PR #2302 full pool 1.571 to 0.837 ms. PR #2303 disjoint store publication 4845 to 2267 ns/op at 32 workers. These are separate focused measurements.
- [ ] Compare Toast and Barn from the same checkpoint under the same command mix and validate the outcomes.
- [ ] Exercise sustained 64, 128, 256, 512 and 1000 player loads with separate identities. Report resource limits, failures and tails.
- [ ] Publish beneficial Barn fixes as they are made, shepherd CI, integrate and verify the resulting gameplay.

# Goal

Make normal inputs and movement faster with physics enabled, and measure active-player capacity. Keep the production executable unchanged. No external services on the test copies.

# State

The current 17:33 dump and its Linux copy match the host SHA-256. The isolated Toast smoke ran normal player commands with native outcome recording. The first two cases of the 27 harness tests initially assumed a Windows profile on Linux. The Windows run passes after selecting the correct platform. The matched 1/16/32 trial is in progress. The VM change is PR #2296. The earlier MOO profile puts #410:do_say at 50.10% cumulative ticks and #2700:scene_lines at 29.15%. Movement frames include #9768:_walk and #1:filter.

The previous three fresh play runs returned 90 outputs at 96 ms median, 2577 ms p90 and 2068 ms median for @go. The isolated 32-resident run had 6390 preemptions, 453285 ms overlapping readmission wait, 4998 ms gate wait, 329 retry waste events and 129 commands/s. The 32-session TCP run committed 14.2/s. The earlier benchmark roster stopped at 578 candidates.

# Decisions and why

1. Keep the original inputs and evidence. Identify unnecessary work on heat, electronics and scheduling paths before changing any shared physics behavior. Verify paid heat and time accounting.
2. Probe foreground readmission, property publication and VM dispatch independently. Keep validation, caller visibility, ticks and deadlines. Use the pinned Elle workflow for isolation changes. Reject optimizations that change semantics or do not help their workload.
3. Measure command output and completion separately. Use disposable database copies, the real catalog, localhost listeners and outbound-off settings. Check schedule identity on bootstrap. Compare the same devices and player identities on both engines.
4. Drive the larger populations with unique connections and recorded command outcomes. Reserve a fresh checkpoint for the integrated measurement. Preserve failures. Do not infer capacity from an idle login count.
5. Publish separate changes against master. Verify each tested head, CI and merge, and distinguish local measurements from live behavior.

# Surprises

The earlier offline account bootstrap rewrote future timers. The Linux path continues in memory and checks for a loopback-only namespace. The requested mongoose tip merges ToastStunt PR #25 and has the same Git tree as the revision of the running release. Built Release, 64-bit, jemalloc off to match the host build flags. The outcome observer for the previous pinned binary cannot be used with the latest executable. The historical paired1733 control failed validation with four Barn transport failures at 32. Keep its diagnostic files.

# Next step

The live MCP reported 693 player objects, fire_stats disabled, and a 549349053-byte checkpoint at 17:33 UTC. The pinned Mongoose Toast source at src/server.cc:1245 supports continuing emergency mode without saving. Use that path inside a Linux loopback-only namespace. The existing outcome observer recognizes the pinned executable. Verify account creation, task outcomes and cleanup.
