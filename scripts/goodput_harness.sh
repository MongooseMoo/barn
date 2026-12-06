#!/usr/bin/env bash
# The goodput workflow's (.github/workflows/goodput-series.yml) shared pieces:
# copying a pinned database, waiting for an idle machine, and one run of the
# real-workload harness. The series measurement and the fixture re-pin gate
# both use them.
#
#   goodput_harness.sh copy SOURCE SHA256 DEST
#       Copy SOURCE to DEST and check its checksum; fail when SOURCE is absent.
#   goodput_harness.sh idle
#       Wait until the 1-minute load average is below IDLE_LOAD, for at most
#       IDLE_WAIT_MINUTES. Prints the last load read; exits 1 if it never was.
#   goodput_harness.sh run TEST DB DB_SHA256 OUT LABEL
#       Run the harness binary TEST once on DB from the current directory
#       (an engine directory), with its output in OUT. Prints only the result
#       line's numbers and the test's verdict, prefixed with LABEL.
#
# The database is a dump of the live world and holds real players' data, and
# the repository's logs are public. Failed harness output is kept only in the
# runner's private state directory.
set -uo pipefail

copy() {
  local source=$1 sha=$2 dest=$3
  if [ ! -e "$source" ]; then
    echo "::error::$source is not on $RUNNER_NAME; run scripts/distribute_fixture.py check on the workstation."
    return 1
  fi
  mkdir -p "$(dirname "$dest")" &&
    cp "$source" "$dest" &&
    echo "$sha  $dest" | sha256sum --check --quiet
}

idle() {
  for _ in $(seq $((IDLE_WAIT_MINUTES * 2))); do
    load=$(cut -d' ' -f1 /proc/loadavg)
    if awk -v load="$load" -v limit="$IDLE_LOAD" 'BEGIN { exit !(load < limit) }'; then
      echo "$load"
      return 0
    fi
    sleep 30
  done
  echo "$load"
  return 1
}

run() {
  local test=$1 sha=$3 label=$5
  out=$4
  export BARN_MONGOOSE_DB=$2
  export BARN_MONGOOSE_PLAYERS="$LEVELS"
  umask 077
  keep_failure() (
    local store="$HOME/.local/state/barn/goodput-failures"
    local stage bundle
    install -d -m 0700 -- "$store" || return
    stage=$(mktemp -d "$(dirname "$out")/failure-XXXXXX") || return
    bundle=$(mktemp "$store/.failure-XXXXXX") || return
    trap 'rm -f -- "$bundle"' EXIT
    tail -c 16M -- "$out" > "$stage/harness.txt" || return
    if [ -n "${BARN_MONGOOSE_LOG_DIR:-}" ] && [ -f "$BARN_MONGOOSE_LOG_DIR/latest.jsonl" ]; then
      tail -c 16M -- "$BARN_MONGOOSE_LOG_DIR/latest.jsonl" > "$stage/latest.jsonl" || return
    fi
    printf 'commit=%s\nsample=%s\nexit=%s\nfixture_sha256=%s\nsound_db_sha256=%s\nmax_bytes_per_log=16777216\n' \
      "$MEASURED_SHA" "$label" "$status" "$sha" "${SOUND_DB_SHA256:-}" > "$stage/run.txt" || return
    tar -czf "$bundle" -C "$stage" . || return
    mv -T -- "$bundle" "$store/run-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT.tar.gz" || return
    find "$store" -maxdepth 1 -type f -name 'run-*.tar.gz' -printf '%T@ %f\n' \
      | sort -nr | tail -n +11 | cut -d ' ' -f2- \
      | while IFS= read -r archive; do rm -- "$store/$archive" || exit; done
  )
  echo "$label: load $(cut -d' ' -f1 /proc/loadavg) before it"
  # An opt-in diagnostic run gets its own temporary JSON collector.
  if [ -n "${BARN_MONGOOSE_LOG_DIR:-}" ]; then
    export BARN_MONGOOSE_LOG_DIR="${out%.txt}-logs"
  fi
  local started load_after
  started=$(date +%s)
  # A failing harness or an empty grep is caught here so the run's verdict prints.
  status=0
  "$test" -test.run '^TestMongooseRealWorkload$' -test.v -test.timeout 20m > "$out" 2>&1 || status=$?
  # Numbers and the test's verdict only; the rest can name players.
  local measures='players=[0-9]+ goodput=[0-9]+/s failed=[0-9]+ uncaught=[0-9]+ abort=[0-9.]+% elided=[0-9]+'
  local timings='p50=[0-9.]+(us|ms|s) p99=[0-9.]+(us|ms|s) p999=[0-9.]+(us|ms|s) max=[0-9.]+(us|ms|s)'
  local allocs='allocs/op=[0-9]+ bytes/op=[0-9]+ GCs=[0-9]+'
  local verdict='^(--- (PASS|FAIL): TestMongooseRealWorkload|PASS$|FAIL$|panic:)'
  grep -oE "$measures $timings $allocs\$|$verdict" "$out" | sed "s/^/$label: /" || true
  load_after=$(cut -d' ' -f1 /proc/loadavg)
  echo "load_after=$load_after" >> "$out"
  echo "$label: exit $status after $(( $(date +%s) - started )) s, load $load_after"
  if [ "$status" -ne 0 ]; then
    if keep_failure >/dev/null 2>&1; then
      echo "::error::Harness $label failed. Private evidence: ~/.local/state/barn/goodput-failures/run-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT.tar.gz on $RUNNER_NAME."
    else
      echo "::error::Harness $label failed, and private evidence could not be saved on $RUNNER_NAME."
    fi
    return "$status"
  fi
}

command=${1:-}
shift || true
case "$command" in
  copy) [ $# -eq 3 ] || { echo "usage: $0 copy SOURCE SHA256 DEST" >&2; exit 2; }; copy "$@" ;;
  idle) [ $# -eq 0 ] || { echo "usage: $0 idle" >&2; exit 2; }; idle ;;
  run) [ $# -eq 5 ] || { echo "usage: $0 run TEST DB DB_SHA256 OUT LABEL" >&2; exit 2; }; run "$@" ;;
  *) echo "usage: $0 copy|idle|run ..." >&2; exit 2 ;;
esac
