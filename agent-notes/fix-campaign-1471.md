<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1471 and record its disposition. | Evidence: Both focused tests failed against the numbered-only paths and passed after adding anonymous objects.
- [ ] Follow any fix through checks, merge, and issue closure.

# Investigate Barn issue 1471

Server startup and offline checkpoint loading call `Database.LowerUnknownBuiltinCalls` before building the store. It enumerates only `Database.Objects`, so anonymous builders never enter the lowering pipeline. The CLI's `ToastCheck` likewise uses `Store.All`, which scans only the numbered directory. Extend lowering to both builder collections and give this diagnostic an explicit full-object view while keeping other `All` callers directory-only.

The format regression initially retained `return missing_builtin(42);` on its loaded anonymous verb. The CLI regression returned success and omitted the anonymous verb's `ord` call. Both passed after sharing the lowering loop and including live out-of-band objects explicitly in the diagnostic.
