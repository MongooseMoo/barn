<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace failing and genuine dependency-install paths and check overlaps. | Evidence: both hosted job logs and all three repository apt setup calls inspected.
- [x] Repair authenticated package installation and verify on representative Linux. | Evidence: Ubuntu 26.04 installed every workflow package with an unrelated feed present, and rejected a missing Release file.
- [x] Commit and draft the PR. | Evidence: shared helper, CI call sites and draft are recorded in this branch.

## Goal

Keep hosted CI dependency installation independent of unrelated package feeds while preserving authenticated apt, the existing package lists and pinned checker integrity.

## Diagnosis and design

Both hosted job logs fetched Ubuntu Resolute distribution indexes, then reported HTTP 403 for the Microsoft `resolute/InRelease` and exited at apt update. The jobs ran in separate hosted regions. The three actual apt call sites are hosted Aspell, hosted Toast dependencies, and the pinned checker Graphviz fallback. No matching open PR appeared in the overlap search.

The shared helper reuses the runner's distribution source file with its configured URLs and signing key, isolates apt's index and package caches for update and install, and fails if that update or the install fails. It keeps Graphviz's existing outer timeout, the Aspell and Toast hosted-runner guards, package lists and checker checksum. It performs no edits to runner source configuration.

## Verification

The downloaded Canonical Ubuntu Base 26.04 AMD64 image passed its published SHA-256 and reported apt 3.2.0. The disposable chroot had the unmodified Ubuntu source and an extra synthetic unavailable source. The exact helper installed the requested packages and `dpkg-query -W` listed every one. `dot -V` reported Graphviz 14.1.2. Both source-file checksums matched before and after, and no synthetic feed appeared in apt output. An isolated mount replaced the selected distro source with a local repository missing its Release file. Apt exited 100 before the install phase. Debian 12 apt 2.6.1 selected the legacy `sources.list` correctly in `--print-uris` mode. `shellcheck -x`, `actionlint` on CI, and `elle-cli-0.1.11-standalone.jar: OK` all exited zero. [Ubuntu Base release files](https://cdimage.ubuntu.com/ubuntu-base/releases/26.04/release/) · [APT source and cache configuration](https://manpages.ubuntu.com/manpages/noble/man5/apt.conf.5.html)

To reproduce the install in a fresh Ubuntu 26.04 test image with its stock apt sources, add the synthetic third-party source under `sources.list.d`, record the source hashes, and run the same helper with the full package set:

```bash
bash scripts/install-ci-packages.sh bison gperf nettle-dev libargon2-dev \
  libaspell-dev aspell-en libcurl4-openssl-dev libjemalloc-dev libpcre2-dev \
  libsqlite3-dev libssl-dev graphviz
dpkg-query -W bison gperf nettle-dev libargon2-dev libaspell-dev aspell-en \
  libcurl4-openssl-dev libjemalloc-dev libpcre2-dev libsqlite3-dev libssl-dev graphviz
dot -V
```

Raw Ubuntu evidence is under `/tmp/barn-ci-apt-resolute.kT1dRLkb` in Debian WSL (`install.log`, `failing.log` and `source-checksums`). The Ubuntu base chroot used the distro public mirrors, while hosted jobs use their regional Ubuntu mirrors. Hosted verification remains for the PR.

## Pull request draft

**Use distribution apt sources for CI dependencies**

Install Aspell, Toast build dependencies and the Graphviz fallback through the same helper. The helper uses the runner's distribution repositories and fresh private package indexes for both update and install. APT continues to verify Release metadata and reports failures from those repositories. The hosted-runner guards, package lists, Graphviz timeout and Elle JAR checksum stay in place. Verified all requested packages in Ubuntu 26.04, with an unrelated source present, and independently verified apt rejected a missing Release file.
