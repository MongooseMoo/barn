import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


LAUNCHER = Path(__file__).with_name("managed-conformance-barn.sh")


@unittest.skipUnless(os.name == "posix", "managed launcher uses Bash")
class ManagedConformanceBarnTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.config = self.root / "base.conf"
        self.config.write_text("OUTBOUND_NETWORK = 1\n", encoding="utf-8")
        self.barn = self.root / "record barn"
        self.barn.write_text(
            "#!/usr/bin/env python3\n"
            "import json, pathlib, sys\n"
            "config = next(arg[9:] for arg in sys.argv if arg.startswith('--config='))\n"
            "print(json.dumps([sys.argv[1:], pathlib.Path(config).read_text()]))\n",
            encoding="utf-8",
        )
        self.barn.chmod(0o700)

    def launch(self, ports, *startup):
        return subprocess.run(
            [str(LAUNCHER), *startup, "--fixture-launch", str(self.barn), str(self.config),
             str(self.root), "41001", f"fixture_ports={ports}", "--db", "fixture.db"],
            capture_output=True, text=True, check=False,
        )

    def test_launcher_keeps_only_exact_owned_endpoints_and_literal_startup_arguments(self):
        result = self.launch("41003,41007", "--start-line", 'return "fixture text";')
        self.assertEqual(result.returncode, 0, result.stderr)
        args, config = json.loads(result.stdout)
        self.assertEqual(args[:3], ["--start-line", 'return "fixture text";', "serve"])
        self.assertEqual(args[-4:], ["--listen", "tcp://127.0.0.1:41001", "--db", "fixture.db"])
        self.assertEqual(
            config,
            "OUTBOUND_NETWORK = 1\n\n"
            "OUTBOUND_ALLOWLIST = 127.0.0.1:41001,127.0.0.1:41003,127.0.0.1:41007\n",
        )
        self.assertEqual(self.config.read_text(encoding="utf-8"), "OUTBOUND_NETWORK = 1\n")

    def test_launcher_can_supply_just_the_primary_listener(self):
        result = self.launch("")
        self.assertEqual(result.returncode, 0, result.stderr)
        _, config = json.loads(result.stdout)
        self.assertTrue(config.endswith("OUTBOUND_ALLOWLIST = 127.0.0.1:41001\n"))

    def test_launcher_rejects_invalid_numbers_before_exec(self):
        result = self.launch("0")
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn("invalid managed listener port", result.stderr)
        self.assertEqual(result.stdout, "")


if __name__ == "__main__":
    unittest.main()
