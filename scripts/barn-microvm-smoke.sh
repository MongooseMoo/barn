#!/usr/bin/env bash
# Boot a bare-metal Barn image on DB with scripts/barn-microvm.sh and check
# that a client can log in and evaluate, that the wall clock is set, and that
# a checkpoint completes. Exits non-zero, printing the console, on failure.
#
# usage: scripts/barn-microvm-smoke.sh IMAGE DB
#
# ACCEL, SMP and MEMORY pass through to scripts/barn-microvm.sh.
set -euo pipefail

if [ $# -ne 2 ]; then
	echo "usage: $0 IMAGE DB" >&2
	exit 2
fi
image=$1
db=$2
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
work=$(mktemp -d)
console=$work/console.txt
transcript=$work/client.txt
port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')

"$here/barn-microvm.sh" "$image" "$db" "$port" --checkpoint-interval 0 >"$console" 2>&1 &
qemu=$!
cleanup() {
	kill "$qemu" 2>/dev/null || true
	wait "$qemu" 2>/dev/null || true
	rm -rf -- "$work"
}
trap cleanup EXIT

fail() {
	echo "bare-metal smoke: $*" >&2
	echo "--- console" >&2
	cat "$console" >&2
	echo "--- client" >&2
	cat "$transcript" >&2 2>/dev/null || true
	exit 1
}

for _ in $(seq 1 600); do
	grep -q 'msg=listening' "$console" && break
	kill -0 "$qemu" 2>/dev/null || fail "QEMU exited before Barn listened"
	sleep 0.2
done
grep -q 'msg=listening' "$console" || fail "Barn did not listen within 120 s"

python3 - "$port" "$transcript" <<'EOF'
import socket, sys, time

port, transcript = int(sys.argv[1]), sys.argv[2]
requests = [
    b"connect wizard\n",
    b"; return {1 + 2, server_version()};\n",
    b"; return time() > 1700000000;\n",
    b"; return dump_database();\n",
]
with socket.create_connection(("127.0.0.1", port), timeout=30) as conn:
    for request in requests:
        conn.sendall(request)
    conn.settimeout(2)
    data = b""
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline and data.count(b"-=!-v-!=-") < 3:
        try:
            chunk = conn.recv(65536)
        except socket.timeout:
            continue
        if not chunk:
            break
        data += chunk
with open(transcript, "wb") as out:
    out.write(data.replace(b"\r\n", b"\n"))
EOF

grep -q '^{1, {3, "' "$transcript" || fail "eval of 1 + 2 did not return 3"
grep -qx '{1, 1}' "$transcript" || fail "time() is not after 2023: the wall clock was not set"
grep -qx '{1, 0}' "$transcript" || fail "dump_database() did not return 0"
for _ in $(seq 1 150); do
	grep -q 'msg="checkpoint complete"' "$console" && break
	sleep 0.2
done
grep -q 'msg="checkpoint complete"' "$console" || fail "the checkpoint did not complete"
echo "bare-metal smoke: passed (login, eval, wall clock, checkpoint)"
