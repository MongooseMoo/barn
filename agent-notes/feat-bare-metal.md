Plan: Q 2026-12-18: "can we make this actuall production-worthy and get it merged?" then "anyway, make it so!"; storage reshaped by Q's answer "both seem fragile. here I'll go off and build ~/code/gonutfs maybe".

- [x] Port the spike's build changes (sqlite and panic-exec gates, tamago and go-net modules) onto master: `GOOS=tamago GOARCH=amd64 GOOSPKG=github.com/usbarmory/tamago go build -tags microvm ./cmd/barn` — Done when it exits 0 and host `go build ./...` and `go vet ./...` exit 0 | Evidence: tamago build of ./cmd/barn rc=0 (tamago-go1.27.5, no tag needed: board import is //go:build tamago); host go build ./... exit 0; go vet builtins/server/cmd/barn/config exit 0; gofmt clean. go-net is added with the network step
- [x] Boot inputs (arguments and database) from QEMU fw_cfg instead of an embedded database: `scripts/tamago-qemu-run.sh` with `-fw_cfg` — Done when an image boots Test.db supplied through fw_cfg and a client eval returns | Evidence: scripts/barn-microvm.sh /tmp/bm/barn Test.db (sha256 1a3f23eb…408e, 2035 bytes) 17777: console "input file path=/db/Test.db bytes=2035", "database loaded objects=8"; client `; return {1+2, server_version(), length(players())};` → {1, {3, "0.0.0-dev+unknown", 3}} under KVM and under ACCEL=tcg (WSL, 1 CPU)
- [x] Wall clock from KVM pvclock, else the CMOS RTC: `eval return time();` in the VM — Done when it is within 5 s of the host clock under KVM and under TCG | Evidence: KVM: boot log "wall clock source=kvmclock", eval time() 1797663595, host date after the 3 s client read 1797663598; TCG: "source=rtc", 1797663599 vs 1797663603 (difference within the read window)
- [x] Listen on 0.0.0.0 under the go-net stack: `--listen tcp://0.0.0.0:7777` in the VM — Done when a client connects through it | Evidence: go.mod replace github.com/usbarmory/go-net => github.com/ctoth/go-net v0.0.0-20261219070310-8627bbece448 (the go-net#11 commit); no GOWORK; console "listening port=7777", debug and operator endpoints listening on 127.0.0.1; client {1, 3} through Barn's default listener and through --listen tcp://0.0.0.0:7777
- [x] OS-dependent builtins (sqlite, exec, memory_usage, fileio) give defined MOO results on bare metal: `eval` probes in the VM — Done when each returns a value or MOO error and none crashes the VM | Evidence: VM probes (try/except): exec → E_INVARG "Does not exist"; sqlite_open → compile error "Unknown built-in function"; memory_usage → E_FILE (no /proc, as Toast); file_list("")/file_mkdir → E_FILE (no files dir); getenv → 0; dump_database → 0 with "checkpoint complete" after checkpoint_lock_tamago.go (was "lock checkpoint ... unsupported operation"); server_log → 0; ftime → float; open_network_connection("10.0.2.2", 80) → #-3; VM alive after all
- [x] CI smoke job (Q 2026-12-19 chose "Smoke now, suite later"): ci.yml job `bare-metal` runs `make build-tamago` and `scripts/barn-microvm-smoke.sh` — Done when the smoke passes locally under TCG, fails on a bad image, and actionlint passes | Evidence: make build-tamago (documented -ldflags "-T 0x10010000 -R 0x1000") built; smoke passed 3/3 under TCG 1 CPU and 1/1 under SMP=2 (login, eval {3, ...}, time() > 1700000000, dump_database 0 + "checkpoint complete"); junk image → "QEMU exited before Barn listened", exit 1; actionlint v1.7.12 on ci.yml exit 0
- [x] Operator documentation for this PR: `docs/bare-metal.md` — Done when build, boot, inputs, clock, network and limits are written from what was run | Evidence: docs/bare-metal.md (linked from README and docs/index.md); every limit observed on this branch: probes (exec E_INVARG, sqlite compile error, memory_usage E_FILE), checkpoint, listener fix, shutdown() hang reproduced and fixed with the overlay; WSL SMP hang and mongoose.world KVM pass from the spike records
- [ ] PR to master with merge queued, the bare-metal job green: `gh pr create` then `gh pr merge --auto` — Done when the PR is merged
- [ ] CI job: tamago build, QEMU boot and managed conformance against the VM: `gh pr checks <n>` — Done when the job is green on the PR
- [ ] Operator documentation: `docs/bare-metal.md` — Done when build, boot, inputs and limits are written from what was run
- [ ] PR to master with merge queued: `gh pr create` then `gh pr merge --auto` — Done when the PR is merged

# feat/bare-metal

## Goal
Barn as a bare-metal (GOOS=tamago) build that is built, booted and conformance-tested in CI.
Earlier history: master's `agent-notes/notes-bare-metal-barn.md`; spike branch
`spike/tamago-bare-metal` (`agent-notes/spike-tamago-bare-metal.md`, results under
`experiments/2026-12-18-tamago-1.27.5-smp/`).

## State
- cmd/barn builds for GOOS=tamago. sqlite family compiled out there (descriptors kept, marked
  unavailable like spellcheck); Toast number parsers moved out of sqlite_raw.go to
  toast_numbers.go; session sqlite table is a type owned by the sqlite files; signals use the
  no-signal variant (renamed signals_nosignal.go, windows || tamago).
- go.mod `go` line rose to 1.27.4 (go-net requires it). CI uses setup-go with go-version-file: go.mod, so it follows.
- internal/baremetal: fw_cfg (port + DMA reads), command line → os.Args, opt/barn/<path> files copied to /<path>,
  virtio-net + gVisor at 10.0.2.15/24 gw 10.0.2.2 (QEMU user-net defaults; ip=/gw= override).
  scripts/barn-microvm.sh IMAGE DB HOST_PORT [args] boots it.
- Clock: kvmclock wall time under KVM, CMOS RTC otherwise (internal/baremetal/clock.go).
- Loopback NIC enabled (go-net GVisorStack.EnableLoopback): debug and operator endpoints listen on
  127.0.0.1 (seen with the go-net fix below).
- Step 4 blocked on go-net: server/connection_manager.go:829 listens on "0.0.0.0" (Barn's default
  too); go-net gvisorFullAddr (gvisor.go:360-375 at ec57ac5) passes it to gVisor as the all-zeros
  address, which tcp bindLocked rejects (CheckLocalAddress → ErrBadLocalAddress). Fix + test
  committed in local clone C:/Users/Q/code/go-net, branch gvisor-unspecified-bind (test red before
  with "bind tcp 0.0.0.0:7777: bad local address", green after). With GOWORK naming that clone,
  Barn's default listener and --listen tcp://0.0.0.0:7777 both accept a client ({1, 3}).
  Q 2026-12-19: "one-line pr shouldn't hurt, do it." → opened usbarmory/go-net#11 from
  ctoth/go-net branch gvisor-unspecified-bind. Upstream merges few outside PRs (only #1-#3 merged).
  go.mod replaces go-net with that fork commit; drop the replace when go-net#11 (or an equivalent) lands.

## Decisions and why
- Persistent storage is not in this branch: tamago keeps files in an in-memory file system
  inside its Go distribution (`src/syscall/fs_tamago.go`, "need never be written to disk"),
  with only `MkDev` as a hook; mongoose.world `files/` is 9.8 GB with sqlite files up to
  2.4 GB; no pure-Go read-write journaling file system exists (libext read-only,
  go-filesystems/ext4 content-only writes, go-diskfs read-only). Q may build gonutfs; the
  Barn file seam is shaped to its API when it exists.
- Board: tamago `board/qemu/microvm` (boots under KVM and, since v1.27.4, TCG). The `gcp`
  board (q35, PCI, NVMe) panics without KVM in `pvclock.Init`; it is only needed for NVMe.
- CI job is a smoke (Q 2026-12-19, AskUserQuestion: "Smoke now, suite later"). The three steps
  inserted before "CI job: ... managed conformance" are this PR; that step and the two after it are
  the storage phase (full suite against the VM, docs and PR for it), after gonutfs.
- The smoke job runs on GitHub-hosted ubuntu-latest for every event: barn-ci-02..05 guests have
  /dev/kvm but no QEMU, and the WSL runner user (github-runner) has no sudo to install it. TCG,
  since hosted /dev/kvm needs a udev rule.
- WSL2 KVM hangs on 2+ CPUs (AMD, nested on Hyper-V); mongoose.world KVM passes. CI on WSL
  runners uses TCG for multi-CPU boots.

## Surprises
- shutdown() never finishes on bare metal (2026-12-19): after Barn closes its listener, Accept returns
  "accept tcp :7777: endpoint is in invalid state" (gVisor gonet wraps the endpoint error with
  errors.New), not net.ErrClosed, so server/connection_manager.go:356 retries forever. The layer
  that owes net.ErrClosed is tamago-go's src/net/net_tamago.go netFD (accept/Read/Write pass errors
  through; Close records nothing). Go fixed the same contract break for js/wasm in its netFD
  (golang/go#50216; net_fake.go returns ErrClosed after close). Patched net_tamago.go (closed
  atomic.Bool; ErrClosed after Close) via go build -overlay: shutdown() → "shutdown complete", final
  checkpoint, QEMU exit 0. Patch: scratchpad ov/net_tamago.go; upstream PR to usbarmory/tamago-go
  needs Q's order.
- Managed conformance needs guest→host files (2026-12-19): the harness refuses to run without the
  admission test, which reads the profile manifest Barn writes to {manifest} (a host path) before
  the port opens (internal/app/app.go:411-427; harness server.py:419,458). Restart tests read
  checkpointed databases from {server_dir}; fileio and exec tests use {server_dir}/files and the
  exec fixtures there (server.py:420-421). Server stdout/stderr go to server.log, so log assertions
  work through the serial console. Exploratory run without admission: "selected packaged
  conformance requires either a selected admission test ..." (rc=4).

## Next step
Step 4 waits on the go-net fix landing upstream; steps 5-7 proceed meanwhile.
