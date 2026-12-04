# Fuzz guest free-page reporting

## Goal

Keep the tracked fuzz guest service aligned with the verified next-start host configuration.

## State

Add passive virtio free-page reporting to the fuzz guest's QEMU launch. The running host had suffered global OOM, and the reporting mechanism was verified on the separate CI guests with a bounded allocation followed by measurable release of host anonymous RSS. Guest RAM, cgroup limits, and routing remain as configured.

The README's three-unit `systemd-analyze verify` command succeeded against the staged host unit, and installed QEMU advertises the `free-page-reporting` device property. The tracked `ExecStart` and staged host `ExecStart` are identical. No open Barn PR touches `.github/runner/` in the current inventory.

## Next step

Coordinator publishes the source repair. The fuzz VM has the option staged for its next normal startup. Verify negotiation then. This repository change does not restart it.
