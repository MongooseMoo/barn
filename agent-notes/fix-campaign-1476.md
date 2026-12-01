<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix stale live caller line numbers under dynamic builtin dispatch. | Evidence: Before the fix direct reported line 3 and dynamic and nested dynamic reported line 1. After the descriptor fix all passed five repeats.
- [ ] Verify the focused regression and exact-head PR CI.
- [ ] Verify native two-parent integration and issue closure.

# Barn #1476 dynamic builtin stack lines

## Goal

Make dynamic builtin calls expose the current line numbers when the direct call needs them.

## State

VM dispatch synchronizes live task frames when the descriptor requests it. The call_function descriptor does not request it, and name dispatch calls the target directly. The same-activation stack read in callers can therefore skip synchronization. Task_stack reads another suspended task, so the current-task synchronization cannot change its result.

The production VM synchronizes line numbers in the yielded path before it hands the suspended result back to the scheduler (`vm/vm.go:1074–1079`). The outer dispatch's missing sync is established for a live stack reader independently of any suspended task behavior.

## Decisions and why

The pinned Toast dispatcher invokes the same builtin whether selected by name or direct ID. Its callers reads the live activations and task_stack reads the suspended VM. Compare the direct and dynamic paths in an explicitly named test driver verb.

Mark the existing descriptor for synchronization. That uses the same dispatch path as direct stack introspection and handles nested dynamic dispatch without adding a second lookup.

## Surprises

The native catalog contract test intentionally hashes policy flags. The original PR's unit job failed there with the new digest, caused by the single intended LineSync flag change. Updated the expected digest and its documented policy history. The contract and authored VM regression passed three focused repeats (`builtins 0.195s`, `vm 0.092s`).

## Next step

The authored test installs the root task activation before using the production VM verb entry point. The post-fix run was `ok github.com/MongooseMoo/barn/vm 0.373s`. Monitor exact-head CI on [PR #1578](https://github.com/MongooseMoo/barn/pull/1578). The recent CI, Elle and Jepsen PR jobs ran on `ubuntu-latest`; Toast's checkpoint comparison remains routed to the separate workstation pool.
