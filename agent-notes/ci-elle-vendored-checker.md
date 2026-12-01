<!-- codex-stop: 01a22b8d-3654-7242-83bf-9917f9b0c655 -->
- [x] Remove the pinned checker build and Clojars retrieval from required isolation jobs | Evidence: the shared action verifies the checked-in Java 21 build and exports its path. The JAR reports elle-cli 0.1.11 and embeds Elle 0.2.8.
- [ ] Verify offline checker startup and full hosted Elle and Jepsen coverage
- [ ] Publish the separate CI fix and verify its activation on the default branch

# Run the required Elle checker from the checkout

## Goal

Prevent the required isolation jobs from stalling on Clojars, as requested during PR #1384. Keep the solution independent of the SQLite change and make it effective for future PRs.

## State

- In the healthy Elle shard for #1384, `lein uberjar` cloned and checked out the pinned upstream source at 08:43:03 UTC. It next logged the `lein-cloverage` POM from Clojars at 08:48:24 and the JAR at 08:53:39. The run was canceled at 08:59:56. No histories had started. [Attempt 1](https://github.com/MongooseMoo/barn/actions/runs/46383957992/attempts/1)
- Both Elle and Jepsen call `.github/actions/elle-cli/action.yml`. The action installs Leiningen and builds the uberjar for every job. The healthy shard passed checker setup on attempt 2 and reached `Check histories`.
- The published elle-cli 0.1.11 release is seven commits behind Barn's pin and uses Elle 0.2.7. Barn's pinned Elle 0.2.8 fixes the register-model version-order bug and is required to replay the saved checkpoint negative control. [Upstream comparison](https://github.com/ligurio/elle-cli/compare/0.1.11...3c25048)
- The checkout now contains one 40,460,882-byte standalone JAR built from the existing source pin with Java 21. The build used Leiningen offline, and the embedded Elle Maven metadata reports `version=0.2.8`. All three job setup call sites load it via the shared action and the verified checksum.
- Jepsen also depended on the old checker action for Leiningen, and independently resolved the workload's Clojars dependencies while compiling current PR sources. The separate shared workload build now preserves the current project, unit tests and JAR assembly with offline Leiningen and a checked-in build-input bundle. The 51,239,179-byte bundle contains the upstream launcher and standalone JAR for Leiningen 2.10.0 plus 492 Maven files used to build the workload, including 112 dependency JARs.
- Executed both actions' real Bash steps with an isolated runner directory and a network namespace containing only loopback. Both checksum verifications passed. The fresh Jepsen build ran one unit test with zero failures and emitted the standalone workload JAR. Elle replayed the saved checkpoint witness with the expected `false`. `actionlint` passed and `zizmor` reported zero medium or high findings. Evidence is in `/tmp/barn-isolation-actions.WupTy5` on WSL Debian.

## Decisions and why

- Carry one checksum-verified standalone JAR built from the existing pinned checker source in the checkout. A clean required job can load it without Leiningen, Maven, Clojars or an evictable cache. Keep Java, Graphviz, the checker inputs, case matrix, required check names and fault controls.
- Record the upstream source pin, version, license and rebuild steps in the existing Elle documentation. Check the candidate archive and replay the saved failure before CI. Publish the change separately so the SQLite PR contains only its optimization.

## Surprises

- The upstream release and the current source pin both label the CLI 0.1.11. The underlying Elle version distinguishes them.

## Next step

Publish the independent PR. Verify its full Elle and Jepsen checks, preserve their artifacts, then take it through the normal merge queue and verify that the default branch contains both offline actions.
