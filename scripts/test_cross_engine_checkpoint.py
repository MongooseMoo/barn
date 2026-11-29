"""cross-engine-checkpoint.sh runs all four sessions, or the one --session names."""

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
[ "$direction-$kind" != "${FAIL_SESSION:-}" ]
"""


class CrossEngineCheckpointTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        scripts = self.root / "scripts"
        scripts.mkdir()
        shutil.copy(SCRIPT, scripts / SCRIPT.name)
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
        import os
        result, sessions = self.run_script(env={**os.environ, "FAIL_SESSION": "barn-first-local"})
        self.assertEqual(result.returncode, 1)
        self.assertEqual(len(sessions), 4)

    def test_an_unknown_session_is_a_usage_error(self):
        result, sessions = self.run_script("--session", "sideways")
        self.assertEqual(result.returncode, 2)
        self.assertIn("sideways", result.stderr)
        self.assertEqual(sessions, [])


if __name__ == "__main__":
    unittest.main()
