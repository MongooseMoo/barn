<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify ownership and lifetime of Unix crypt output | Evidence: libxcrypt documents the shared result and Barn calls `strdup` on it without serialization
- [x] Prepare focused regression and publication draft | Evidence: `builtins/crypto_unix_test.go` and `G:/barn-sol-campaign/evidence/issue-1401/pr-body.md`
- [ ] Verify hosted Unix cgo checks

# Issue 1401

## Goal

Protect the Unix cgo `crypt` result through its copy to Go without changing hashing behavior.

## State

`builtins/crypto.go` sends the DES path and the normalized bigcrypt segments through `cryptDESPlatform`. It is Barn's only wrapper around the native `crypt` symbol. `crypt_wrapper` calls `crypt` and duplicates its static result with `strdup`. The documented [libxcrypt lifetime](https://github.com/besser82/libxcrypt/blob/develop/doc/crypt.3) allows a later thread's call to overwrite the buffer before the first thread finishes `strdup`.

## Decisions and why

Serialize just the C wrapper, which already contains the call and result duplication. Keep the existing native implementation, nil handling, and allocator ownership, and let Go copy the independent allocation after unlocking.

## Surprises

Windows and non-cgo use the Go implementation. The prior documented Debian oracle launch failed with an executable I/O error, so verify the cgo-only test in hosted Linux CI. The existing `Build & unit tests` job invokes `go test ./...` without disabling cgo.

## Next step

Publish and verify the exact hosted Unix cgo test. The regression uses eight distinct synthetic inputs and compares each parallel subtest against its serial DES result. `git diff --check` passed. The open PR inventory did not show related crypt or cgo work.
