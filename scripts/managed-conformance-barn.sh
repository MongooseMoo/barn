#!/usr/bin/env bash
# The conformance runner may prepend startup options before our launcher args.
set -euo pipefail

startup=()
while (( $# )) && [[ $1 != --fixture-launch ]]; do
  startup+=("$1")
  shift
done
if (( $# < 6 )) || [[ $6 != fixture_ports=* ]]; then
  echo "missing managed conformance launcher arguments" >&2
  exit 2
fi
barn=$2
base_config=$3
server_dir=$4
primary=$5
fixture_ports=${6#fixture_ports=}
shift 6

if [[ -n "$fixture_ports" && ! "$fixture_ports" =~ ^[0-9]+(,[0-9]+)*$ ]]; then
  echo "invalid managed fixture ports" >&2
  exit 2
fi
IFS=, read -r -a reserved <<< "$fixture_ports"
endpoints=()
for port in "$primary" "${reserved[@]}"; do
  if [[ ! "$port" =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 )); then
    echo "invalid managed listener port: $port" >&2
    exit 2
  fi
  endpoints+=("127.0.0.1:$port")
done

if grep -Eiq '^[[:space:]]*OUTBOUND_ALLOWLIST[[:space:]]*=' "$base_config"; then
  echo "managed conformance launcher requires a base config without an outbound allowlist" >&2
  exit 2
fi
config=$(mktemp "$server_dir/barn-fixtures.XXXXXX")
cp -- "$base_config" "$config"
allowlist=$(IFS=,; printf '%s' "${endpoints[*]}")
printf '\nOUTBOUND_ALLOWLIST = %s\n' "$allowlist" >> "$config"

exec "$barn" "${startup[@]}" serve --config="$config" --listen "tcp://127.0.0.1:$primary" "$@"
