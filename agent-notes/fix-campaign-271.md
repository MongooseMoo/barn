<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Trace frame allocation and current lifetime rules | Evidence: current pool, dispatch, traceback and checkpoint source.
- [x] Measure and verify a remaining independent allocation improvement | Evidence: four bounded benchmark samples per side and three focused race runs.
- [ ] Verify hosted managed conformance.

# Barn issue 271

Hosted Build job 142887485748 failed the former relative allocation assertion: 200 absent-args-local calls allocated 288, and optimized present-args-local calls also allocated 288. The absent path's allocation did not increase. Repair the test against an independent ordinary-dispatch control while retaining a case where constructing the list adds one allocation.

The revised assertion bounds unused two-argument calls against the same verb with zero arguments, which leaves room for one owned copy per call and exposes a second allocation. The original relative advantage remains pinned on a three-argument control. Measured 94 bare, 294 unused pair, 294 unused triple, 494 used triple across 200 calls in each of three repeats. Exact hosted failure: `200 calls without an args variable allocated 288, with one 288; want at least 150 fewer`. No production change in this correction.

Compare historical VM frame allocations with current pools and normal verb execution.

The original 16-player profile attributed 43% of allocated bytes to call-frame setup. The current tree has a frame recycling pool and contiguous locals allocator; that historical share cannot be assigned to the current call path without a matched profile. Initial check of #1649, #1651, and #1653 found no hosted failures.

The actual implementation is a recycled frame pool with contiguous LIFO locals, reused across VM runs under caps. Existing #602 also avoids temporary frame copies and rerunning local defaults. Task call stacks and traceback may retain argument slice headers after pop, so pooling or borrowing arguments for the frame lifetime is unsafe. The remaining normal call allocates an independent operand slice before lookup, then a second list header if a one- or two-argument callee reads `args`. For those arities, the existing inline immutable list constructors can own the argument payload and serve both uses.

The initial one-argument trial reduced allocation count but raised total bytes about 8 B/call on Windows. Restrict ordinary stack borrowing to two arguments. The two-argument nested fixture saved two allocations per outer iteration with roughly stable bytes. The checkpoint fixture initially supplied an unbound top-level player; its synthetic verbs now use explicit test-owned object #0.

The two-argument dispatch borrows the popped stack range only through synchronous verb lookup. No stack writer runs before copying the inputs. A callee reading args gets an immutable NewList2 whose capped elements also serve the frame and activation; other callees receive an independently owned slice. Spliced calls and other fixed arities retain their original handling. The existing frame limits and list quota checks run before frame ownership changes. This does not pool argument storage into the frame, so trace, retry, fork, snapshot and finalization consumers keep their existing lifetimes.

At 100 outer and 100 inner calls per benchmark operation, the nested fixture went 996 → 796 allocations with about 68.7 kB/op both sides. The single-argument and unused-args controls remained 292 and 192 allocations. Raw receipts are `G:/barn-sol-campaign/evidence/271-before.txt` and `271-after-two.txt`. Both focused race suites passed three runs, including a managed internal checkpoint writer/readback and restored nested result. The user-facing 1p/16p allocation target and matched whole-workload comparison remain open.
