#!/usr/bin/env bash
# Boot a bare-metal Barn image (GOOS=tamago, see docs/bare-metal.md) under QEMU's
# microvm machine and serve DB on 127.0.0.1:HOST_PORT.
#
# usage: scripts/barn-microvm.sh IMAGE DB HOST_PORT [BARN_SERVE_ARGS...]
#
# DB reaches the guest through QEMU's fw_cfg device as /db/<basename>, and Barn's
# arguments through the kernel command line. Barn listens on its default port,
# 7777, on every guest interface. QEMU runs in the foreground with the
# serial console on stdout, so stopping this script stops the machine.
#
# Environment:
#   ACCEL   accelerator flags (default: KVM with the host CPU). Software
#           emulation: ACCEL="-accel tcg,thread=multi -cpu max"
#   SMP     processor count (default 1)
#   MEMORY  guest memory (default 4G)
set -euo pipefail

if [ $# -lt 3 ]; then
	echo "usage: $0 IMAGE DB HOST_PORT [BARN_SERVE_ARGS...]" >&2
	exit 2
fi
image=$1
db=$2
host_port=$3
shift 3

accel=${ACCEL:--enable-kvm -cpu host,invtsc=on,kvmclock=on}
guest_db=/db/$(basename "$db")
# QEMU user networking puts the guest at 10.0.2.15 (internal/baremetal/boot.go).
guest_port=7777

# shellcheck disable=SC2086 # ACCEL is a list of flags
exec qemu-system-x86_64 \
	-machine microvm,x-option-roms=on,pit=off,pic=off,rtc=on \
	-global virtio-mmio.force-legacy=false \
	$accel \
	-smp "${SMP:-1}" -m "${MEMORY:-4G}" \
	-no-reboot -nographic -monitor none -serial stdio \
	-device virtio-net-device,netdev=net0 \
	-netdev "user,id=net0,hostfwd=tcp:127.0.0.1:$host_port-10.0.2.15:$guest_port" \
	-fw_cfg "name=opt/barn$guest_db,file=$db" \
	-kernel "$image" \
	-append "serve --db $guest_db $*"
