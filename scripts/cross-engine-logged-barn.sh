#!/usr/bin/env bash
# Keep one log per child while preserving the PID observed by the harness.
set -eu
exec "$(dirname "${BASH_SOURCE[0]}")/managed-conformance-barn.sh" "$@" "--log-dir=$BARN_CHECKPOINT_LOG_DIR/$$"
