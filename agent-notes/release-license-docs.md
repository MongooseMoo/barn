# Release: license, notices, README, docs site

Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"
- [x] Restore LICENSE from 9702a500 (`git show 9702a500:LICENSE`). Done when LICENSE is MIT with LF endings. Evidence: LICENSE written from that blob. | Evidence: LICENSE written from that blob.
- [x] Remove the seven root DLLs (`git rm argon2.dll ...`) and their hygiene-test entries. Done when `go test -run 'Hygiene|Repository' -count=1 .` passes. Evidence: ok github.com/MongooseMoo/barn 2.942s. | Evidence: ok github.com/MongooseMoo/barn 2.942s.
- [x] Prove Barn runs without them (`barn.exe --version`, `moo.exe -e "return 1 + 2;"` from a directory without DLLs). Done when both succeed. Evidence: version line printed, => 3. | Evidence: version line printed, => 3.
- [x] README "How Barn was built" and "License" sections; docs/index.md (`ls` of every linked doc). Done when every link target exists. Evidence: all 11 docs listed. | Evidence: all 11 docs listed.
- [x] Secret scan of all history (`git log --all -p -G <key patterns>`). Done when no key matches and the pipeline finds a known string. Evidence: no matches; control string found in 9702a500 and 8a00f71e. | Evidence: no matches; control string found in 9702a500 and 8a00f71e.
- [x] Commit (`git commit`). Done when `git log -1` shows the commit. | Evidence: "Restore the MIT license and drop the Windows Toast DLLs", 12 files changed
- [x] Push and open the PR, queue auto-merge (`git push`, `gh pr create`, `gh pr merge --auto`). Done when the PR shows auto-merge enabled. | Evidence: PR #2360, autoMergeRequest set

## Goal
Before Barn's v1.0.0 announcement (Q, 2026-12-18): restore the MIT license, deal with
third-party files shipped without licenses, explain in the README how Barn was built,
and make the GitHub Pages site (https://mongoosemoo.github.io/barn/) serve a page.

## State
Done on branch release/license-docs:
- LICENSE restored from commit 9702a500 (MIT, added 2026-02-26, deleted 2026-05-06 by
  the "cleanup" commit 8a00f71e). Line endings normalised to LF.
- The seven Windows DLLs at the root (argon2, sqlite3, pcre, nettle-8, libgcc_s_seh-1,
  libstdc++-6, libwinpthread-1) are deleted, with their entries in
  repository_hygiene_test.go's protected list and the README paragraph that kept them.
- README: "How Barn was built" and "License" sections.
- docs/index.md: landing page for the Pages site (Pages builds master:/docs; there
  was no index, so the site returned 404).
- Secret scan of all history (git log --all -p -G for AWS, GitHub, OpenAI, Anthropic,
  Slack, Google keys and private-key headers): no matches. The pipeline was checked
  on a known string first. Password-shaped strings are test fixtures only.

## Decisions and why
- DLLs deleted instead of given notices: Barn does not load them. The only cgo is
  builtins/crypto_unix.go (Unix) and the optional aspell tag; SQLite is
  modernc.org/sqlite (pure Go). A Windows barn.exe built from this branch names only
  system DLLs (kernel32, ntdll, winmm, powrprof, bcryptprimitives; psapi lazily) and
  runs --version and moo -e with none of the seven present. They were runtime
  libraries for a Windows ToastStunt build (prompts/build-toast-oracle.md), which
  CLAUDE.md already excludes from oracle work. Their provenance and versions are not
  recorded anywhere, so correct notices could not be written, and libstdc++/libgcc are
  GPL with the GCC runtime exception.
- Go module licenses for release binaries are handled by the release workflow
  (release/release-workflow), which bundles them in each archive.

## Next step
Merge. The release workflow is a separate PR.
