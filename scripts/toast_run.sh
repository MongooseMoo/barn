#!/usr/bin/env bash
# Run the pinned ToastStunt with any compile-time option changed and any
# system call made to fail, so every statement in spec/ can be run.
#
#   toast_run.sh [--set NAME[=VALUE]]... [--unset NAME]... [--cmake ARG]...
#                [--fault EXPR]... [--path FILE] [--preload FILE.c] [--db FILE]
#                [--stdin FILE] [--keep DIR] [--time SECONDS] [--binary] -- ARGS...
#
#   --set, --unset  change a #define in src/include/options.h
#   --cmake         an argument for cmake, such as -DUSE_JEMALLOC=ON or
#                   -DCMAKE_BUILD_TYPE=Debug (which leaves NDEBUG undefined)
#   --fault         an strace expression that makes a system call fail, such as
#                   inject=listen:error=EADDRINUSE  or
#                   inject=clone,clone3:error=EAGAIN:when=3+
#   --path          limits every --fault to system calls on this path
#   --preload       C file built as a shared library and loaded first, to make
#                   a library function fail (malloc, curl_easy_init, crypt)
#   --binary        build only, and print the binary's path for --server-command
#   --keep          copy the run's directory here afterwards
#
# ARGS go to the server unchanged. It runs in an empty directory holding in.db,
# a copy of --db. Example, emergency mode with the input in em.txt:
#
#   toast_run.sh --set OWNERSHIP_QUOTA --stdin em.txt --db Test.db -- -e -p 0 in.db out.db
#
# Prints the server's output and its exit status; 124 means --time (20) ran out.
# Builds are kept in ~/.cache/toast-run, one for each set of options.
set -euo pipefail

usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 2; }
repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
edits=() cmake=() trace=() preload='' db='' stdin=/dev/null keep='' limit=20 only=0
while [ $# -gt 0 ]; do
  case "$1" in
    --set) edits+=("set $2"); shift 2 ;;
    --unset) edits+=("unset $2"); shift 2 ;;
    --cmake) cmake+=("$2"); shift 2 ;;
    --fault) trace+=(-e "$2"); shift 2 ;;
    --path) trace+=(-P "$2"); shift 2 ;;
    --preload) preload=$(realpath -- "$2"); shift 2 ;;
    --db) db=$(realpath -- "$2"); shift 2 ;;
    --stdin) stdin=$(realpath -- "$2"); shift 2 ;;
    --keep) keep=$2; shift 2 ;;
    --time) limit=$2; shift 2 ;;
    --binary) only=1; shift ;;
    --) shift; break ;;
    *) usage ;;
  esac
done

ref=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["implementation_ref"])' "$repo/profiles/toast/stock-wsl-testdb.json")
ref=${TOAST_REF:-$ref}
cache=${TOAST_RUN_CACHE:-$HOME/.cache/toast-run}
key=$(printf '%s\n' "checked options" "$ref" "${edits[@]}" -- "${cmake[@]}" | sha256sum | cut -c1-16)
build=$cache/$key
mkdir -p "$cache"
exec 9> "$build.lock"
flock 9
if [ ! -x "$build/build/moo" ]; then
  rm -rf "$build"
  git init -q "$build"
  git -C "$build" fetch -q --depth 1 https://github.com/MongooseMoo/toaststunt.git "$ref"
  git -C "$build" checkout -q --detach FETCH_HEAD
  python3 - "$build/src/include/options.h" "${edits[@]}" <<'PY'
import re, sys
path, text = sys.argv[1], open(sys.argv[1]).read()
for edit in sys.argv[2:]:
    verb, _, rest = edit.partition(" ")
    name, _, value = rest.partition("=")
    define = r"#[ \t]*define[ \t]+%s\b[^\n]*$" % re.escape(name)
    # A #define in force comes before one that is only a commented example.
    for start in (r"^[ \t]*", r"^[ \t]*/\*[ \t]*"):
        line = re.compile(start + define, re.M)
        if line.search(text):
            break
    else:
        sys.exit(f"options.h has no #define {name}; use --cmake for it")
    text = line.sub(f"#define {name} {value}".rstrip() if verb == "set" else "", text, count=1)
open(path, "w").write(text)
PY
  mkdir "$build/build"
  if ! (cd "$build/build" && cmake -DCMAKE_BUILD_TYPE=Release -DCMAKE_EXPORT_COMPILE_COMMANDS=ON "${cmake[@]}" ..) > "$build/build.log" 2>&1; then
    tail -30 "$build/build.log" >&2
    exit 1
  fi
  # Ask the compiler what each option is now, so that no run uses a build in
  # which the requested change had no effect.
  python3 - "$build" "${edits[@]}" <<'PY'
import json, re, shlex, subprocess, sys
build = sys.argv[1]
entry = next(e for e in json.load(open(f"{build}/build/compile_commands.json")) if e["file"].endswith("/server.cc"))
args = shlex.split(entry["command"])
del args[args.index("-o"):args.index("-o") + 2]
args = [a for a in args if a != "-c" and a != entry["file"]]
out = subprocess.run(args + ["-E", "-dM", "-x", "c++", f"{build}/src/include/options.h"], cwd=entry["directory"],
                     check=True, capture_output=True, text=True).stdout
real = dict(re.findall(r"^#define (\w+) ?(.*)$", out, re.M))
for edit in sys.argv[2:]:
    verb, _, rest = edit.partition(" ")
    name, _, value = rest.partition("=")
    if verb == "unset" and name in real:
        sys.exit(f"{name} is still defined as {real[name]!r}")
    if verb == "set" and (name not in real or value and real[name].split() != value.split()):
        sys.exit(f"{name} is {real.get(name)!r}, not {value!r}")
PY
  if ! cmake --build "$build/build" -j4 >> "$build/build.log" 2>&1; then
    tail -30 "$build/build.log" >&2
    exit 1
  fi
fi
flock -u 9
moo=$build/build/moo
if [ "$only" = 1 ]; then echo "$moo"; exit 0; fi

run=$(mktemp -d)
trap 'rm -rf -- "$run"' EXIT
mkdir "$run/files" "$run/executables"
[ -z "$db" ] || cp -- "$db" "$run/in.db"
command=("$moo" "$@")
if [ -n "$preload" ]; then
  cc -shared -fPIC -o "$run.so" "$preload" -ldl
  trap 'rm -rf -- "$run" "$run.so"' EXIT
  command=(env "LD_PRELOAD=$run.so" "${command[@]}")
fi
if [ "${#trace[@]}" -gt 0 ]; then
  command=(strace -f -o "$run/strace.log" "${trace[@]}" "${command[@]}")
fi
status=0
(cd "$run" && timeout -k 3 "$limit" "${command[@]}" < "$stdin" 2>&1) || status=$?
echo "[exit $status]"
if [ -f "$run/strace.log" ]; then
  count=$(grep -c '(INJECTED)' "$run/strace.log" || true)
  echo "[$count system calls failed on purpose]"
  [ "$count" -gt 0 ] || { echo "the fault never happened, so this run shows nothing" >&2; exit 1; }
fi
[ -z "$keep" ] || cp -r -- "$run" "$keep"
