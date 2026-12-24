#!/usr/bin/env bash
# Run the checkpoint restart tests across engines, in both directions: one
# engine writes the checkpoint and the other resumes from it. A restart test
# that only ever restarts Barn as Barn passes even when Barn's checkpoint
# import and export are wrong in the same way.
#
# Usage: cross-engine-checkpoint.sh [--session SESSION] BARN TOAST SUITE
#   BARN     Linux barn binary built from this checkout
#   TOAST    stock ToastStunt moo binary (profiles/toast/stock-wsl-testdb.json)
#   SUITE    moo-conformance-tests checkout, with its submodules
#   SESSION  run only this session (CI runs each as its own job); default all four
#
# Each direction runs two groups of managed tests (scripts/cross-engine-session.sh):
#   - the suite's own tests that restart on the database the server wrote
#     (its kept_db_restart marker): barn-first-suite (raw and converted
#     checkpoints, see #981 below), toast-first-suite;
#   - this checkout's tests/mongoose-conformance/server/*checkpoint*.yaml:
#     sessions barn-first-local, toast-first-local.
# All selected sessions run even when an earlier one fails; the exit status is
# 1 when any failed. The harness picks free ports and gives every server its
# own temporary directory, so concurrent copies of this script do not collide.
set -uo pipefail

sessions="barn-first-suite barn-first-local toast-first-suite toast-first-local"
usage="usage: $0 [--session barn-first-suite|barn-first-local|toast-first-suite|toast-first-local] BARN TOAST SUITE"
selected="$sessions"
if [ "${1:-}" = "--session" ]; then
    case " $sessions " in
        *" ${2:-} "*) selected="$2" ;;
        *) echo "unknown session '${2:-}'; $usage" >&2; exit 2 ;;
    esac
    shift 2
fi
if [ "$#" -ne 3 ]; then
    echo "$usage" >&2
    exit 2
fi
barn="$(realpath -e "$1")" || exit 2
toast="$(realpath -e "$2")" || exit 2
suite="$(realpath -e "$3")" || exit 2
repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

local_root="$repo/tests/mongoose-conformance"
local_paths=()
for file in "$local_root"/server/*checkpoint*.yaml; do
    if [ ! -f "$file" ]; then
        echo "no checkpoint tests match $local_root/server/*checkpoint*.yaml" >&2
        exit 2
    fi
    local_paths+=("--moo-suite-path=server/$(basename "$file")")
done

# Candidate suites may only read a database inside this checkout.
mkdir -p "$repo/.tmp"
work="$(mktemp -d "$repo/.tmp/cross-engine.XXXXXX")" || exit 2
trap 'rm -rf "$work"' EXIT
cp -R "$suite/src/moo_conformance/_db/." "$work/" || exit 2

status=0
retain_barn_lifecycle() {
    python3 - "$1" "$2" <<'PY'
import json
from pathlib import Path
import sys

events = {
    "listening", "checkpoint started", "checkpoint complete",
    "initiating shutdown", "shutting down", "shutdown complete",
    "checkpoint failed", "final checkpoint failed",
    "final checkpoint skipped (checkpointing disabled)",
    "#0:shutdown_started() failed",
    "#0:checkpoint_started() failed", "#0:checkpoint_finished() failed",
}
log_root, destination = map(Path, sys.argv[1:])
destination.parent.mkdir(parents=True, exist_ok=True)
with destination.open("w", encoding="utf-8") as output:
    for log in sorted(log_root.glob("*/latest.jsonl")):
        for line in log.read_text(encoding="utf-8", errors="replace").splitlines():
            try:
                event = json.loads(line)
            except ValueError:
                continue  # SIGKILL can leave an incomplete final record.
            if isinstance(event, dict) and event.get("msg") in events:
                row = {key: event[key] for key in ("time", "level", "msg", "duration_ms") if key in event}
                output.write(json.dumps({"process": log.parent.name, **row}) + "\n")
PY
}

run() {
    local session="$1" label="$2" direction="$3"
    shift 3
    case " $selected " in
        *" $session "*) ;;
        *) return ;;
    esac
    local log_dir=
    if [ -n "${BARN_CHECKPOINT_EVIDENCE_DIR:-}" ]; then
        log_dir="$work/$session-logs"
    fi
    echo "=== $label ==="
    if BARN_CHECKPOINT_LOG_DIR="$log_dir" bash "$repo/scripts/cross-engine-session.sh" "$barn" "$toast" "$suite" "$direction" "$@"; then
        echo "=== $label: passed ==="
    else
        echo "=== $label: FAILED ==="
        status=1
        if [ -n "$log_dir" ]; then
            retain_barn_lifecycle "$log_dir" "$BARN_CHECKPOINT_EVIDENCE_DIR/$session.jsonl"
        fi
    fi
}

packaged=(
    "--server-db=$suite/src/moo_conformance/_db/Test.db"
    "--server-db-dir=$suite/src/moo_conformance/_db/startup"
)
local=(
    "--candidate-root=$repo"
    "--moo-suite-root=$local_root"
    "${local_paths[@]}"
    "--server-db=$work/Test.db"
    "--server-db-dir=$work/startup"
)

# Stock Toast cannot load Barn's frames for suspended object builtins
# (#981). Exercise only these two new cases through the documented transfer
# command. Keep every other restart on the unmodified checkpoint.
transfer="create_initialize_suspended_across_checkpoint or recreate_initialize_suspended_across_checkpoint"
run barn-first-suite "Barn writes, Toast resumes: suite tests" barn-first "${packaged[@]}" \
    -k "capability_admission or not ($transfer)"
case " $selected " in
    *" barn-first-suite "*)
        export TOAST_LOADABLE_LOG="$work/transfer.log"
        run barn-first-suite "Barn writes, Toast resumes: object continuations" barn-first-toast-loadable \
            "${packaged[@]}" -k "capability_admission or ($transfer)"
        python3 - "$repo/scripts" "$TOAST_LOADABLE_LOG" <<'PY' || status=1
from pathlib import Path
import sys

sys.path.insert(0, sys.argv[1])
from fuzz_cross_engine import CONVERTED_RE, KNOWN_981, omissions

log = Path(sys.argv[2]).read_text(encoding="utf-8")
summary = omissions(log)
print("Object continuation transfer:", summary)
expected = {f"{op}: {KNOWN_981}": 1 for op in ("create", "recreate")}
# The session-scoped restart_engine fixture probes a fresh Test.db before
# the two actual restarts. Only those restarts should omit a task each.
if CONVERTED_RE.findall(log) != ["0", "1", "1"] or summary["reasons"] != expected:
    sys.exit("unexpected checkpoint omissions")
PY
        ;;
esac
run barn-first-local "Barn writes, Toast resumes: Barn checkpoint tests" barn-first "${local[@]}"
run toast-first-suite "Toast writes, Barn resumes: suite tests" toast-first "${packaged[@]}"
run toast-first-local "Toast writes, Barn resumes: Barn checkpoint tests" toast-first "${local[@]}"
exit "$status"
