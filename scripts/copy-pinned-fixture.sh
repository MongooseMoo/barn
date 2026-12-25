#!/usr/bin/env bash
# copy-pinned-fixture.sh DEST: copy the Mongoose dump goodput-series.yml pins to
# DEST and check that it is the pinned one. Run from the repository root.
#
# A new pin reaches the hosts outside the workstation through
# scripts/distribute_fixture.py, which the workstation runs every five minutes;
# the copy to every host takes about 40 minutes, so wait for it.
set -euo pipefail
dest=${1:?usage: copy-pinned-fixture.sh DEST}
pin() { awk -v key="$1:" '$1 == key { print $2 }' .github/workflows/goodput-series.yml; }
fixture=$(pin FIXTURE)
for _ in $(seq 120); do
  [ -e "$fixture" ] && break
  echo "$fixture is not on $RUNNER_NAME yet; waiting for scripts/distribute_fixture.py."
  sleep 30
done
if [ ! -e "$fixture" ]; then
  echo "::error::$fixture did not reach $RUNNER_NAME within 60 minutes; run scripts/distribute_fixture.py check on the workstation."
  exit 1
fi
mkdir -p "$(dirname "$dest")"
cp "$fixture" "$dest"
echo "$(pin FIXTURE_SHA256)  $dest" | sha256sum --check --quiet
