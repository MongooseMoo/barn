"""cross-engine-checkpoint.sh runs all four sessions, or the one --session names."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parent / "cross-engine-checkpoint.sh"

# Stands in for cross-engine-session.sh: records its direction and the
# arguments that tell the suite sessions from the local ones.
FAKE_SESSION = """#!/usr/bin/env bash
direction="$4"
kind=suite
for arg in "$@"; do
    case "$arg" in --candidate-root=*) kind=local ;; esac
done
echo "$direction-$kind" >> "$(dirname "$0")/../sessions.log"
if [ -n "${BARN_CHECKPOINT_LOG_DIR:-}" ]; then
    mkdir -p "$BARN_CHECKPOINT_LOG_DIR/1234"
    printf '%s\n' '{"time":"now","level":"INFO","msg":"initiating shutdown","message":"private input"}' \
        '{"msg":"private command","data":"private input"}' \
        '{"msg":"checkpoint complete","duration_ms":7,"path":"private database"}' \
        '{"msg":' > "$BARN_CHECKPOINT_LOG_DIR/1234/latest.jsonl"
fi
[ "$direction-$kind" != "${FAIL_SESSION:-}" ]
"""


class CrossEngineCheckpointTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        scripts = self.root / "scripts"
        scripts.mkdir()
        shutil.copy(SCRIPT, scripts / SCRIPT.name)
        for name in ("fuzz_cross_engine.py", "bench_differ.py", "fuzz_differential.py"):
            shutil.copy(SCRIPT.with_name(name), scripts / name)
        (scripts / "cross-engine-session.sh").write_text(FAKE_SESSION, newline="\n")
        server = self.root / "tests" / "mongoose-conformance" / "server"
        server.mkdir(parents=True)
        (server / "a_checkpoint.yaml").write_text("")
        (self.root / "suite" / "src" / "moo_conformance" / "_db").mkdir(parents=True)
        for name in ("barn", "moo"):
            (self.root / name).write_text("")

    def run_script(self, *extra, env=None):
        args = ["bash", (self.root / "scripts" / SCRIPT.name).as_posix(), *extra,
                (self.root / "barn").as_posix(), (self.root / "moo").as_posix(), (self.root / "suite").as_posix()]
        result = subprocess.run(args, capture_output=True, text=True, env=env)
        log = self.root / "sessions.log"
        return result, log.read_text().split() if log.exists() else []

    def test_without_a_selector_all_four_sessions_run_in_order(self):
        result, sessions = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(sessions, ["barn-first-suite", "barn-first-local", "toast-first-suite", "toast-first-local"])

    def test_a_selector_runs_only_that_session(self):
        for session in ("barn-first-suite", "barn-first-local", "toast-first-suite", "toast-first-local"):
            with self.subTest(session=session):
                (self.root / "sessions.log").unlink(missing_ok=True)
                result, sessions = self.run_script("--session", session)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(sessions, [session])

    def test_a_failed_session_fails_the_script_after_the_rest_ran(self):
        result, sessions = self.run_script(env={**os.environ, "FAIL_SESSION": "barn-first-local"})
        self.assertEqual(result.returncode, 1)
        self.assertEqual(len(sessions), 4)

    def test_failed_session_keeps_only_barn_lifecycle_records(self):
        evidence = self.root / "evidence"
        result, sessions = self.run_script(env={
            **os.environ,
            "FAIL_SESSION": "barn-first-local",
            "BARN_CHECKPOINT_EVIDENCE_DIR": str(evidence),
        })
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(len(sessions), 4)
        retained = evidence / "barn-first-local.jsonl"
        self.assertEqual(list(evidence.iterdir()), [retained])
        records = [json.loads(line) for line in retained.read_text().splitlines()]
        self.assertEqual(records, [
            {"process": "1234", "time": "now", "level": "INFO", "msg": "initiating shutdown"},
            {"process": "1234", "msg": "checkpoint complete", "duration_ms": 7},
        ])
        self.assertEqual(list((self.root / ".tmp").iterdir()), [])

    def test_failed_session_capture_preserves_barn_process_identity_and_startup_args(self):
        scripts = self.root / "scripts"
        session = SCRIPT.with_name("cross-engine-session.sh")
        shutil.copy(session, scripts / session.name)
        for name in ("cross-engine-logged-barn.sh", "managed-conformance-barn.sh"):
            launcher = SCRIPT.with_name(name)
            shutil.copy(launcher, scripts / launcher.name).chmod(0o755)
        profiles = self.root / "profiles" / "barn"
        profiles.mkdir(parents=True)
        (profiles / "outbound-on.conf").write_text("OUTBOUND_NETWORK = 1\n")
        fake_uv = scripts / "uv"
        fake_uv.write_text("""#!/usr/bin/env python3
from pathlib import Path
import shlex
import subprocess
import sys

command = sys.argv[sys.argv.index("--restart-server-command") + 1]
server_dir = Path(__file__).resolve().parents[1].as_posix()
command = command.format(db="Test.db", port=12345, manifest="profile.json", server_dir=server_dir, fixture_ports="12346")
argv = shlex.split(command)
argv[1:1] = ["--start-line", "one; $literal {braces}", "--start-script", "callback startup.moo"]
subprocess.run(argv, check=True)
sys.exit(1)
""", newline="\n")
        fake_uv.chmod(0o755)
        barn = self.root / "barn"
        barn.write_text("""#!/usr/bin/env bash
set -eu
test "$1" = --start-line
test "$2" = 'one; $literal {braces}'
test "$3" = --start-script
test "$4" = 'callback startup.moo'
test "$5" = serve
for argument in "$@"; do
    case "$argument" in --log-dir=*) log_dir="${argument#--log-dir=}" ;; esac
done
test "${log_dir##*/}" = "$$"
mkdir -p "$log_dir"
printf '%s\n' '{"msg":"shutdown complete"}' > "$log_dir/latest.jsonl"
""", newline="\n")
        barn.chmod(0o755)
        evidence = self.root / "evidence with spaces"
        result, _ = self.run_script("--session", "toast-first-local", env={
            **os.environ,
            "PATH": str(scripts) + os.pathsep + os.environ["PATH"],
            "BARN_CHECKPOINT_EVIDENCE_DIR": str(evidence),
        })
        self.assertEqual(result.returncode, 1, result.stderr)
        retained = evidence / "toast-first-local.jsonl"
        row = json.loads(retained.read_text())
        self.assertEqual(row["msg"], "shutdown complete")
        self.assertTrue(row["process"].isdigit())

    def test_a_restarted_toast_gets_its_profile_manifest_and_startup_args(self):
        scripts = self.root / "scripts"
        for name in ("cross-engine-session.sh", "managed-conformance-toast.sh"):
            shutil.copy(SCRIPT.with_name(name), scripts / name).chmod(0o755)
        profile = self.root / "profiles" / "toast" / "stock-wsl-testdb.json"
        profile.parent.mkdir(parents=True)
        profile.write_text('{"features": {"feature.fork": true}}')
        # The conversion this direction runs before Toast, reduced to its exec.
        (scripts / "toast-loadable-restart.sh").write_text(
            '#!/usr/bin/env bash\nexec "$2" "$3" "$3.new" -p "$4"\n', newline="\n")
        fake_uv = scripts / "uv"
        fake_uv.write_text("""#!/usr/bin/env python3
import json
import os
import shlex
import subprocess
import sys

command = sys.argv[sys.argv.index("--restart-server-command") + 1]
argv = shlex.split(command.format(db="Test.db", port=12345, manifest="profile.json"))
argv[1:1] = json.loads(os.environ["STARTUP"])
os.chdir(os.environ["SERVER_DIR"])
subprocess.run(argv, check=True)
""", newline="\n")
        fake_uv.chmod(0o755)
        toast = self.root / "moo"
        toast.write_text("#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > toast-arguments\n", newline="\n")
        toast.chmod(0o755)
        startup = ["--start-line", "one; $literal {braces}"]
        for direction, options in (("barn-first", startup), ("barn-first-toast-loadable", [])):
            with self.subTest(direction=direction):
                server_dir = self.root / direction
                server_dir.mkdir()
                result = subprocess.run(
                    ["bash", (scripts / "cross-engine-session.sh").as_posix(), (self.root / "barn").as_posix(),
                     toast.as_posix(), (self.root / "suite").as_posix(), direction],
                    capture_output=True, text=True, env={
                        **os.environ,
                        "PATH": str(scripts) + os.pathsep + os.environ["PATH"],
                        "SERVER_DIR": str(server_dir),
                        "STARTUP": json.dumps(options),
                    })
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((server_dir / "profile.json").read_text(), profile.read_text())
                self.assertEqual((server_dir / "toast-arguments").read_text().splitlines(),
                                 [*options, "Test.db", "Test.db.new", "-p", "12345"])

    def test_an_unknown_session_is_a_usage_error(self):
        result, sessions = self.run_script("--session", "sideways")
        self.assertEqual(result.returncode, 2)
        self.assertIn("sideways", result.stderr)
        self.assertEqual(sessions, [])


if __name__ == "__main__":
    unittest.main()
