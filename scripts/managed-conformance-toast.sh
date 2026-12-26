#!/usr/bin/env bash
# Start Toast as the managed harness's restart engine, first writing the
# profile manifest Barn writes for itself with --profile-manifest. Without it
# the harness takes the engine to have none of its profile's features and skips
# every test that requires one.
#
# Usage: managed-conformance-toast.sh [STARTUP-OPTION...] --profile PROFILE MANIFEST COMMAND [ARGUMENT...]
#   PROFILE   the verified profile of the Toast that COMMAND starts
#   MANIFEST  the harness's {manifest} path
# The harness inserts startup options immediately after the executable; they
# are passed on immediately after COMMAND.
set -euo pipefail

startup=()
while (( $# )) && [[ $1 != --profile ]]; do
  startup+=("$1")
  shift
done
if (( $# < 4 )); then
  echo "missing managed Toast launcher arguments" >&2
  exit 2
fi
cp -- "$2" "$3"
exec "$4" "${startup[@]}" "${@:5}"
