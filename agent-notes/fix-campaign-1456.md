<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm TLS handshake key-pair I/O and parsing and document the rotation contract. | Evidence: addListener sets GetCertificate to tls.LoadX509KeyPair, which performs two os.ReadFile calls and tls.X509KeyPair. Existing loopback test requires immediate rotation.
- [ ] Measure file reading separately from parsing and publish the verified improvement.
- [ ] Pass CI and merge through the queue. Keep the linked issue open for any remaining per-handshake I/O.

# Barn issue 1456

## Goal

Reduce repeated TLS listener key-pair work while preserving immediate rotation and fail-closed handshake behavior.

## State

Wave 14 cleared with 30 successful checks per PR and only the workstation Toast comparison queued. Preflight found no supported file watcher. The existing addListener comment and TestRuntimeTLSListenerReadsKeyPairAtEachHandshake require the very next handshake to see replacement or missing PEM files. A one-second polling interval cannot satisfy that contract.

`server/connection_manager.go:750-768` calls the standard library's file loader through GetCertificate on a real network listener. Its source reads the cert and key separately and then parses both. Repeated reads and key validation are real. Successful listeners should still see rotations on the next handshake and errors while the current pair is missing, unreadable, or invalid. Only parsing unchanged content can be skipped with that observation contract. Open PR #1551 edits connection history elsewhere in the file.

## Decisions and evidence

Cache the parsed pair per listener after both current files are read, keyed by a SHA-256 digest of each file. An unchanged pair reuses the certificate. Missing and mismatched material fails the current handshake. A valid replacement takes effect on the next handshake.

Five local Windows runs passed the loopback rotation test with missing and mismatched key checks. In the RSA-2048 key-pair callback benchmark, the five-run ranges were 340–344 µs and 158 allocs/op before, and 120–130 µs and 10 allocs/op on a cache hit. Reading both files alone measured 122–139 µs and 10 allocs/op. This measures key-pair work with local files, not total handshake time. Reference issue #1456 without closing it because the two reads remain.
