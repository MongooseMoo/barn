#!/usr/bin/env bash
# Keep one log per child while preserving the PID observed by the harness.
set -eu
exec "$BARN_CHECKPOINT_BINARY" serve "$@" "--log-dir=$BARN_CHECKPOINT_LOG_DIR/$$"
