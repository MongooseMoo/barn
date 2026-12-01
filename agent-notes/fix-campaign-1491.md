<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1491 and record its disposition. | Evidence: The original store changed its live parent and replaced the existing anonymous object. Focused store and format tests passed after the fix.
- [ ] Follow any fix through checks, merge, and issue closure.

# Investigate Barn issue 1491

`db/format/reader.go:109` passes a finished anonymous builder's object to `Store.AddAnonymous`. At `db/store/store_core.go:945`, the loader stores that exact pointer under its identity, even when the map already has an object there. `ObjectBuilder.SetParents` directly stores the supplied slice, so changing that slice after ingestion changes the published object. Duplicate saved anonymous identities can reach the store because the format reader appends each builder without deduplicating. Detach non-verb state as `Store.Add` does, reject a duplicate before any mutation, and propagate that error out of database loading.

`go test ./db/store -run '^TestAddAnonymousPreservesPublishedObject$' -count=1` originally reported `caller changed published parent to #42, want #0` and `duplicate changed published object to "duplicate", want original`. After the change that test and the database-to-store error-propagation regression both passed.
