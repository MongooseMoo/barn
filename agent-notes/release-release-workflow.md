Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"
- [x] Write scripts/release-dist.sh, a make dist target and .github/workflows/release.yml (`make dist VERSION=v1.2.3`). Done when the files exist | Evidence: written on branch release/release-workflow
- [x] Run make dist in WSL Debian (`make dist VERSION=v0.0.1`). Done when five archives and SHA256SUMS exist and the linux/amd64 barn runs | Evidence: 5 archives + SHA256SUMS; barn --version printed 0.0.1; moo -e returned => 3; 37 license sections
- [x] Commit (`git commit`). Done when `git log -1` shows the commit | Evidence: "Build release archives and a draft release from version tags", 5 files
- [x] Publish after #2360 merges, since dist copies LICENSE (`git rebase origin/master`, `git push`, `gh pr create`, `gh pr merge --auto`). Done when the PR shows auto-merge enabled | Evidence: #2360 merged; rebased onto origin/master, pushed, PR #2383 opened with auto-merge enabled

# Release: build and draft-release workflow

## Goal
Part 5 of the v1.0.0 release plan (Q, 2026-12-18): a workflow that builds release
binaries. Tagging and publishing the release wait for Q's go-ahead.

## State
- scripts/release-dist.sh VERSION builds barn, moo, moo_client and barn_logs with
  CGO_ENABLED=0 for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and
  windows/amd64, stamps buildinfo.Release, and packs each with LICENSE, README.md and
  THIRD_PARTY_LICENSES.txt (Go toolchain, internal/argon2, wasm-tools, and every
  linked module on any platform; a module without a license file stops the build).
- make dist VERSION=... runs it; dist/ is gitignored.
- .github/workflows/release.yml runs on a pushed v* tag and creates a draft release
  with the archives. Nothing happens until a tag is pushed.

## Decisions and why
- cgo off for every target: the deployment build already uses CGO_ENABLED=0 and
  builtins/crypto_nocgo.go is that path, so one Linux runner cross-compiles all.
- GOAMD64 left at Go's v1 default: the Makefile says generic release artifacts keep
  v1; v3 stays for the Mongoose deployment build.
- Draft release, so publishing is a separate step Q takes.

## Surprises
- In WSL on /mnt/c the binary printed "unknown revision": Go did not stamp VCS data
  there. On the runner's own checkout it should; unverified until the first tag.

## Next step
Rebase on master after #2360 merges, then publish.
