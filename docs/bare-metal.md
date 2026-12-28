# Bare-metal Barn

Barn builds for [TamaGo](https://github.com/usbarmory/tamago) (`GOOS=tamago`),
which runs a Go program with no operating system underneath: the Go runtime
starts on the virtual processor and Barn is the only program on the machine.
The supported target is QEMU's `microvm` machine, through TamaGo's
`board/qemu/microvm` package.

This is not yet a way to run a game. There is no persistent storage: files,
checkpoints included, live in memory and are lost when the machine stops (see
[Limits](#limits)).

## Build

Install the tamago-go toolchain from its
[release page](https://github.com/usbarmory/tamago-go/releases) (CI uses
`tamago-go1.27.5`), then pass its `go` command to the Makefile:

```bash
make build-tamago TAMAGO=/usr/local/tamago-go/bin/go
```

This runs `GOOS=tamago GOARCH=amd64 GOOSPKG=github.com/usbarmory/tamago go build
-ldflags "-T 0x10010000 -R 0x1000" ./cmd/barn` and writes `bin/barn-tamago`,
an ELF image QEMU loads with `-kernel`.

## Boot

```bash
scripts/barn-microvm.sh bin/barn-tamago Test.db 7777
scripts/barn-microvm.sh bin/barn-tamago Test.db 7777 --checkpoint-interval 0 -v
```

The script runs `qemu-system-x86_64` in the foreground with the serial console
(Barn's log) on stdout, and forwards `127.0.0.1:7777` on the host to Barn's
default listener in the guest. Arguments after the port are passed to
`barn serve`. Environment variables:

| Variable | Default | Meaning |
|----------|---------|---------|
| `ACCEL` | `-enable-kvm -cpu host,invtsc=on,kvmclock=on` | Accelerator flags; `-accel tcg,thread=multi -cpu max` uses software emulation |
| `SMP` | `1` | Processor count |
| `MEMORY` | `4G` | Guest memory |

`scripts/barn-microvm-smoke.sh IMAGE DB` boots an image and checks a login, an
eval, the wall clock and a checkpoint; the CI job `Bare-metal boot` runs it on
Test.db under software emulation.

## Inputs

QEMU passes inputs through its firmware configuration device (fw_cfg), which
`internal/baremetal` reads at boot:

- The kernel command line (`-append`) becomes Barn's arguments.
  `ip=<CIDR>` and `gw=<address>` words set the network instead.
- Every fw_cfg file named `opt/barn/<path>` is copied to `/<path>` in the
  in-memory file system. `barn-microvm.sh` passes the database as
  `opt/barn/db/<name>` and starts Barn with `--db /db/<name>`.

## Clock

TamaGo starts the clock at the Unix epoch. At boot Barn sets it from the KVM
host wall clock (kvmclock) when running under KVM, and from the emulated CMOS
real-time clock otherwise. The boot log names the source:
`bare-metal boot: wall clock source=kvmclock`.

## Network

The guest has the microvm board's virtio-net device, driven by
[go-net](https://github.com/usbarmory/go-net) with the gVisor TCP/IP stack, and
a loopback interface (the debug and operator endpoints listen on 127.0.0.1).
The default address is `10.0.2.15/24` with gateway `10.0.2.2`, matching QEMU
user networking. Outbound connections work: `open_network_connection()` to
the gateway succeeds.

go-net passed a `0.0.0.0` listen address to gVisor as a non-local address,
which made Barn's default listener fail with `bad local address`. `go.mod`
replaces go-net with a fork carrying the fix
([usbarmory/go-net#11](https://github.com/usbarmory/go-net/pull/11)) until it
lands upstream.

## Limits

- **No persistent storage.** TamaGo's file system is in memory. A checkpoint
  completes, but the database it writes is gone when the machine stops.
- **No sqlite.** Barn's sqlite driver (modernc.org/sqlite) has no TamaGo port, so
  the `sqlite_*` builtins do not exist: verbs calling them do not compile
  (`Unknown built-in function`). Their builtin numbers stay reserved, so
  compiled programs do not shift.
  Barn does not start with `COMMIT_LOG = 1`, whose log is a SQLite file.
- **No processes.** `exec()` raises `E_INVARG` ("Does not exist").
- **No `/proc`.** `memory_usage()` raises `E_FILE`, as ToastStunt does when it
  cannot read `/proc/self/statm`.
- **`shutdown()` does not stop the machine.** After Barn closes its listener,
  tamago-go's `net` package reports the closed listener's `Accept` with gVisor's
  "endpoint is in invalid state" instead of `net.ErrClosed`, so Barn's accept loop
  keeps retrying and shutdown never finishes. Stop QEMU instead. With that fixed in
  tamago-go's `src/net/net_tamago.go`, `shutdown()` takes its final checkpoint and
  QEMU exits.
- **No signals.** There is no process to signal; stop QEMU.
- **File I/O** works against the in-memory file system only; there is no
  `files/` directory unless one is passed in.
- **Multiple processors under WSL2's KVM hang.** On an AMD host with WSL2
  (nested under Hyper-V, QEMU 7.2), anything allocating on two or more
  processors hangs; software emulation and KVM on a bare Linux host (Intel,
  QEMU 10.0) both pass. The cause has not been separated. Use `SMP=1` or
  `ACCEL="-accel tcg,thread=multi -cpu max"` there.
- **No conformance run yet.** The managed suite reads Barn's profile manifest and
  checkpoints from host files, which needs storage the guest can write to the
  host. CI boots the image and checks it; it does not run the suite.
