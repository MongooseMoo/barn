#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
context=$1
shift
suite="$root/moo-conformance-tests"
# Another profile of profiles/barn: outbound-on, or commit-log.
profile=${BARN_CONFORMANCE_PROFILE:-outbound-on}
cd -- "$root"
exec uv run --project "$suite" --frozen moo-conformance \
  -m "admission or conformance" \
  --server-command "$root/scripts/managed-conformance-barn.sh --fixture-launch $root/bin/barn $root/profiles/barn/$profile.conf {server_dir} {port} fixture_ports={fixture_ports} --db {db} --profile-id=barn-linux-testdb-$profile --profile-manifest={manifest} --log-dir=$root/conformance-logs --log-file={log}" \
  --server-db="$suite/src/moo_conformance/_db/Test.db" \
  --server-db-dir="$suite/src/moo_conformance/_db/startup" \
  --moo-host=127.0.0.1 \
  --oracle-profile-manifest="$root/profiles/toast/stock-wsl-testdb.json" \
  --fail-on-unexpected-skip \
  --strict-markers \
  --admission-evidence-output="$root/conformance-admission.json" \
  --admission-evidence-context="$context" \
  -q \
  --junitxml="$root/conformance-results.xml" \
  "$@"
