Plan: Q 2026-12-18: "can we make this actuall production-worthy and get it merged?" then "anyway, make it so!"; storage reshaped by Q's answer "both seem fragile. here I'll go off and build ~/code/gonutfs maybe".

- [x] Port the spike's build changes (sqlite and panic-exec gates, tamago and go-net modules) onto master: `GOOS=tamago GOARCH=amd64 GOOSPKG=github.com/usbarmory/tamago go build -tags microvm ./cmd/barn` — Done when it exits 0 and host `go build ./...` and `go vet ./...` exit 0 | Evidence: tamago build of ./cmd/barn rc=0 (tamago-go1.27.5, no tag needed: board import is //go:build tamago); host go build ./... exit 0; go vet builtins/server/cmd/barn/config exit 0; gofmt clean. go-net is added with the network step
- [ ] Boot inputs (arguments and database) from QEMU fw_cfg instead of an embedded database: `scripts/tamago-qemu-run.sh` with `-fw_cfg` — Done when an image boots Test.db supplied through fw_cfg and a client eval returns
- [ ] Wall clock from KVM pvclock, else the CMOS RTC: `eval return time();` in the VM — Done when it is within 5 s of the host clock under KVM and under TCG
- [ ] Listen on 0.0.0.0 under the go-net stack: `--listen tcp://0.0.0.0:7777` in the VM — Done when a client connects through it
- [ ] OS-dependent builtins (sqlite, exec, memory_usage, fileio) give defined MOO results on bare metal: `eval` probes in the VM — Done when each returns a value or MOO error and none crashes the VM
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
- go.mod `go` line rose to 1.27.2: tamago v1.27.5 requires it. Check CI's Go setup.

## Decisions and why
- Persistent storage is not in this branch: tamago keeps files in an in-memory file system
  inside its Go distribution (`src/syscall/fs_tamago.go`, "need never be written to disk"),
  with only `MkDev` as a hook; mongoose.world `files/` is 9.8 GB with sqlite files up to
  2.4 GB; no pure-Go read-write journaling file system exists (libext read-only,
  go-filesystems/ext4 content-only writes, go-diskfs read-only). Q may build gonutfs; the
  Barn file seam is shaped to its API when it exists.
- Board: tamago `board/qemu/microvm` (boots under KVM and, since v1.27.4, TCG). The `gcp`
  board (q35, PCI, NVMe) panics without KVM in `pvclock.Init`; it is only needed for NVMe.
- WSL2 KVM hangs on 2+ CPUs (AMD, nested on Hyper-V); mongoose.world KVM passes. CI on WSL
  runners uses TCG for multi-CPU boots.

## Surprises

## Next step
Step 1.
