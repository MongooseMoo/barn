"""Safety regressions for the multiplayer benchmark; no real servers/signals."""
import json
import os
import random
import signal
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

import bench_players as bench


class BarnOutboundTests(unittest.TestCase):
    def test_explicit_off_sets_both_profile_and_command_line(self):
        with tempfile.TemporaryDirectory() as root:
            directory = Path(root)
            server = bench.BarnServer(directory, directory / "run.db", 7777, Path(sys.executable),
                                      no_outbound=True)
            server.bootstrap_password = "unique-test-fixture"
            with patch.object(bench.subprocess, "Popen") as launch, patch.object(bench, "wait_port"):
                try:
                    server.start()
                finally:
                    if server.log_file:
                        server.log_file.close()
            cmd = launch.call_args.args[0]
            self.assertIn("--no-outbound", cmd)
            self.assertIn("--loopback-moo-listeners", cmd)
            self.assertIn("-test.run=^TestMongooseTCP$", cmd)
            self.assertEqual(launch.call_args.kwargs["env"]["BARN_BENCH_BOOT"], server.bootstrap_password)
            self.assertNotIn(server.bootstrap_password, json.dumps(server.identity))
            self.assertIn("tcp://127.0.0.1:7777", cmd)
            platform = "linux" if sys.platform == "linux" else "windows"
            self.assertEqual(cmd[cmd.index("--profile-id") + 1], f"barn-{platform}-mongoose-outbound-off")
            config = cmd[cmd.index("--config") + 1]
            self.assertEqual(Path(config).name, "mongoose-outbound-off.conf")
            self.assertEqual(server.identity["config"], config)


class LocalPairTests(unittest.TestCase):
    def test_toast_continues_without_dumping_or_exposing_bootstrap(self):
        with tempfile.TemporaryDirectory() as root, patch.object(bench.socket, "if_nameindex", return_value=[(1, "lo")]), \
                patch.object(bench, "sha256_file", return_value="digest"), \
                patch.object(bench.subprocess, "check_output", return_value="source"), \
                patch.object(bench.subprocess, "Popen") as launch, patch.object(bench, "wait_port"):
            directory = Path(root)
            binary = directory / "mongoose" / "build" / "moo"
            server = bench.ToastServer(directory, directory / "run.db", 7777, local=True, exe=binary)
            server.bootstrap_password = "a" * 32
            try:
                server.start()
                command = launch.call_args.args[0]
                self.assertEqual(command[0], str(binary.resolve()))
                self.assertEqual(server.identity["source_commit"], "source")
                self.assertEqual(server.identity["executable_sha256"], "digest")
                self.assertIn("-O", command)
                self.assertIn("127.0.0.1", command)
                script = launch.return_value.stdin.__enter__.return_value.write.call_args.args[0]
                self.assertTrue(script.endswith(b"continue\n"))
                self.assertNotIn(b"quit\n", script)
                self.assertIn(server.bootstrap_password.encode(), script)
                self.assertNotIn(server.bootstrap_password, json.dumps(server.identity))
            finally:
                if server.log_file:
                    server.log_file.close()

    def test_non_loopback_namespace_rejected_before_launch(self):
        with patch.object(bench.socket, "if_nameindex", return_value=[(1, "lo"), (2, "eth0")]):
            with self.assertRaisesRegex(RuntimeError, "loopback"):
                bench.ToastServer(Path("."), Path("run.db"), 7777, local=True)


class ToastCleanupTests(unittest.TestCase):
    def server(self, root):
        server = bench.ToastServer.__new__(bench.ToastServer)
        server.run_dir = root
        server.db_copy = root / "run.db"
        server.db_wsl = "/tmp/this-session/run.db"
        server.pid_file = root / "toast.pid"
        server.port = 7777
        server.proc = None
        server.observer = None
        server.log_file = None
        return server

    def test_no_launched_pid_never_searches_or_signals_existing_listener(self):
        with tempfile.TemporaryDirectory() as root:
            server = self.server(Path(root))
            calls = []

            def fake_wsl(*args, **kwargs):
                calls.append(args)
                if args[0] == "bash" and "ss " in args[-1]:
                    return 'LISTEN users:(("moo",pid=99999,fd=3))'
                if args[0] == "bash":
                    return bench.TOAST_MOO + " /tmp/another-session/run.db 7777"
                return ""

            with patch.object(bench, "wsl", side_effect=fake_wsl):
                server.stop()
            self.assertEqual(calls, [])

    def test_cleanup_uses_only_recorded_pid_and_exact_paths(self):
        with tempfile.TemporaryDirectory() as root:
            server = self.server(Path(root))
            server.pid_file.write_text("12345", encoding="ascii")
            with patch.object(bench, "wsl", return_value="") as call:
                server.stop()
            args = call.call_args.args
            self.assertEqual(args[:2], ("python3", "-c"))
            self.assertEqual(args[3:], ("12345", bench.TOAST_MOO, server.db_wsl))


class CleanupReportTests(unittest.TestCase):
    def test_broken_warmup_marks_cohort_invalid_and_keeps_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, out = root / "source.db", root / "run"
            source.write_bytes(b"disposable test fixture")
            server = Mock(identity={}, host="127.0.0.1")
            server.start.return_value = 0.0
            login = Mock(seconds=0, proxy_sent=False)
            control = Mock()
            control.eval.side_effect = [([], []), ([1], [])]

            def simulate_window(conns, rngs, stats, duration, record, timeout):
                if not record:
                    stats[0].broken = "look: no terminal acknowledgement"
                return 0.1

            args = ["bench", "--engine", "toast", "--players", "1", "--no-repair",
                    "--db", str(source), "--out", str(out)]
            with (patch.object(sys, "argv", args),
                  patch.object(bench.time, "sleep"),
                  patch.multiple(
                      bench, load_login_script=Mock(return_value=("proxy", "user", "pass")),
                      ToastServer=Mock(return_value=server), log=Mock(),
                      connect_control=Mock(return_value=(control, login)), install_completion_probe=Mock(),
                      guest_login=Mock(return_value=(1, login)),
                      LineConn=Mock(), arm_bracket=Mock(), completed_command=Mock(return_value=[]),
                      run_window=Mock(side_effect=simulate_window))):
                self.assertEqual(bench.main(), 1)
            report = json.loads((out / "run.json").read_text())
            self.assertNotIn("error", report, report.get("error"))
            result = report["results"][0]
            self.assertEqual(result["failed"], 0)
            self.assertEqual(result["broken_connections"], ["look: no terminal acknowledgement"])
            self.assertTrue((out / "run.db").is_file())
            self.assertIn("invalid (broken connection)", (out / "report.md").read_text())

    def test_cleanup_failure_preserves_original_error_and_database(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            source = root / "source.db"
            source.write_bytes(b"disposable test fixture")
            sound = root / "sound.sqlite"
            sound.write_bytes(b"sound catalog fixture")
            out = root / "run"
            server = Mock(identity={})
            server.start.side_effect = RuntimeError("startup failed")
            server.stop.side_effect = RuntimeError("ownership mismatch")
            with (patch.object(sys, "argv", ["bench", "--engine", "toast", "--db", str(source), "--sound", str(sound), "--out", str(out)]),
                  patch.object(bench, "load_login_script", return_value=("proxy", "user", "pass")),
                  patch.object(bench, "ToastServer", return_value=server),
                  patch.object(bench, "log")):
                self.assertEqual(bench.main(), 1)
            report = json.loads((out / "run.json").read_text())
            self.assertEqual(report["error"], "RuntimeError: startup failed")
            self.assertEqual(report["cleanup_error"], "RuntimeError: ownership mismatch")
            self.assertTrue((out / "run.db").is_file())
            self.assertEqual((out / "files" / "sqlite" / "sound.sqlite").read_bytes(), sound.read_bytes())
            self.assertEqual(report["fixture"]["sound"]["sha256"], bench.sha256_file(sound))
            self.assertEqual(report["fixture"]["sound"]["copy_sha256"], bench.sha256_file(sound))


class GuestLoginTests(unittest.TestCase):
    class Conn:
        def __init__(self):
            self.sent = []

        def send_line(self, line):
            self.sent.append(line)

        def wait_for(self, patterns, timeout):
            return bench.USERNAME_PROMPT, [bench.USERNAME_PROMPT]

    def control(self, *connected):
        ctl = Mock()
        ctl.eval.side_effect = [(list(players), []) for players in connected]
        return ctl

    def test_guest_is_the_player_that_connected_during_the_login(self):
        conn = self.Conn()
        ctl = self.control([2], [2], [2, 9])
        with patch.object(bench.time, "sleep"):
            guest, login = bench.guest_login(conn, ctl, "PROXY line", "immediate", 1.5)
        self.assertEqual(guest, 9)
        self.assertEqual(conn.sent, ["PROXY line", "guest"])
        self.assertTrue(login.proxy_sent)

    def test_two_new_players_during_one_login_are_refused(self):
        with patch.object(bench.time, "sleep"), self.assertRaises(RuntimeError):
            bench.guest_login(self.Conn(), self.control([2], [2, 9, 10]), None, "never", 1.5)


class WorldFilesTests(unittest.TestCase):
    def test_world_files_archive_is_extracted_into_the_disposable_world(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            source = root / "source.db"
            source.write_bytes(b"disposable test fixture")
            stage = root / "stage"
            (stage / "files" / "users" / "7" / "13630" / "databases").mkdir(parents=True)
            (stage / "files" / "users" / "7" / "13630" / "databases" / "notes.sqlite").write_bytes(b"user db")
            (stage / "executables").mkdir()
            (stage / "executables" / "tz").write_bytes(b"#!/bin/sh\n")
            archive = root / "world-files.tar"
            with tarfile.open(archive, "w") as tar:
                tar.add(stage / "files", arcname="files")
                tar.add(stage / "executables", arcname="executables")
            out = root / "run"
            server = Mock(identity={})
            server.start.side_effect = RuntimeError("startup failed")
            argv = ["bench", "--engine", "toast", "--db", str(source), "--world-files", str(archive), "--out", str(out)]
            with (patch.object(sys, "argv", argv), patch.object(sys, "platform", "linux"),
                  patch.object(bench, "load_login_script", return_value=("proxy", "user", "pass")),
                  patch.object(bench, "ToastServer", return_value=server),
                  patch.object(bench, "log")):
                self.assertEqual(bench.main(), 1)
            self.assertEqual((out / "files" / "users" / "7" / "13630" / "databases" / "notes.sqlite").read_bytes(), b"user db")
            self.assertEqual((out / "executables" / "tz").read_bytes(), b"#!/bin/sh\n")
            report = json.loads((out / "run.json").read_text())
            self.assertEqual(report["fixture"]["world_files"]["sha256"], bench.sha256_file(archive))


class ComparisonTests(unittest.TestCase):
    def test_both_reports_actual_missing_source_before_launch(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            args = ["bench", "--engine", "both", "--db", str(root / "missing.db"),
                    "--out", str(root / "pair")]
            with (patch.object(sys, "argv", args), patch.object(bench, "load_login_script"),
                  patch.object(bench, "ToastServer") as toast, patch.object(bench, "log")):
                self.assertEqual(bench.main(), 1)
            toast.assert_not_called()
            comparison = json.loads((root / "pair" / "comparison.json").read_text())
            self.assertFalse(comparison["valid"])
            self.assertIn("fixture not found", comparison["engines"]["toast"]["errors"][0])
            self.assertIsNone(comparison["engines"]["toast"]["run"])

    def test_both_preserves_independent_reports_and_rejects_unmatched_cohorts(self):
        for scenario in ("valid", "broken cohort", "different fixture", "cleanup failure",
                         "missing second report", "missing second metadata"):
            with self.subTest(scenario=scenario), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                output = root / "pair"
                checkpoint, sound = root / "fixture.db", root / "sound.sqlite"
                observed = []

                def simulate_engine(args):
                    self.assertEqual((args.db, args.sound, args.players), (checkpoint, sound, "1,16"))
                    observed.append(args.engine)
                    if args.engine == "barn" and scenario == "missing second report":
                        raise OSError("second engine stopped before publishing")
                    args.out.mkdir()
                    broken = args.engine == "barn" and scenario == "broken cohort"
                    fixture = "different" if args.engine == "barn" and scenario == "different fixture" else "same"
                    run = {
                        "fixture": {"sha256": fixture, "copy_sha256": fixture, "sound": {"sha256": "sound"}},
                        "mix": [], "levels": [1, 16],
                        "server": {"executable_sha256": args.engine},
                        "results": [
                            {"players": count, "p50_ms": 2, "p99_ms": 9,
                             "completed_per_s": 20, "completed": 100, "failed": 0,
                             "broken_connections": ["timeout"] if broken and count == 16 else []}
                            for count in (1, 16)
                        ],
                    }
                    if scenario == "cleanup failure":
                        run["cleanup_error"] = "server did not stop"
                    if args.engine == "barn" and scenario == "missing second metadata":
                        del run["fixture"]
                        del run["levels"]
                    (args.out / "run.json").write_text(json.dumps(run), encoding="utf-8")
                    return int(broken)

                argv = ["bench", "--engine", "both", "--db", str(checkpoint),
                        "--sound", str(sound), "--out", str(output)]
                with (patch.object(sys, "argv", argv),
                      patch.object(bench, "run_engine", side_effect=simulate_engine),
                      patch.object(bench, "log")):
                    self.assertEqual(bench.main(), int(scenario != "valid"))
                pair = json.loads((output / "comparison.json").read_text())
                self.assertEqual(pair["valid"], scenario == "valid")
                self.assertIs(pair["committed_goodput_valid"], False)
                self.assertEqual(pair["inputs_match"], scenario in ("valid", "broken cohort"))
                self.assertEqual(observed, ["toast"] if scenario == "cleanup failure" else ["toast", "barn"])
                for engine in observed:
                    if engine == "barn" and scenario == "missing second report":
                        self.assertIsNone(pair["engines"][engine]["run"])
                        self.assertIn("second engine stopped", pair["engines"][engine]["errors"][0])
                        continue
                    self.assertEqual(pair["engines"][engine]["identity"]["executable_sha256"], engine)
                    self.assertTrue((output / pair["engines"][engine]["run"]).is_file())


class BootstrapScheduleTests(unittest.TestCase):
    def test_reads_schedule_from_native_producer_checkpoint(self):
        checkpoint = bench.REPO_ROOT / "engine" / "testdata" / "toast-suspended-call.db"
        self.assertEqual(bench.checkpoint_schedule(checkpoint),
                         [["suspended", 1656954001, 1794030538, 0]])

    def test_main_retains_bootstrap_failure_provenance_and_input(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source.db"
            source.write_bytes(b"original")
            out = root / "run"
            with (patch.object(sys, "argv", ["bench", "--engine", "toast", "--db", str(source), "--out", str(out)]),
                  patch.object(bench, "load_login_script", return_value=None),
                  patch.object(bench, "bootstrap_control_account", side_effect=RuntimeError("changed saved task scheduling")),
                  patch.object(bench, "ToastServer") as server,
                  patch.object(bench, "log")):
                self.assertEqual(bench.main(), 1)
            server.assert_not_called()
            report = json.loads((out / "run.json").read_text())
            self.assertEqual(report["fixture"]["sha256"], bench.sha256_file(source))
            self.assertIs(report["committed_goodput_valid"], False)
            self.assertIn("changed saved task scheduling", report["error"])
            self.assertEqual((out / "run.db").read_bytes(), b"original")
            markdown = (out / "report.md").read_text(encoding="utf-8")
            self.assertIn("Committed goodput is unverified", markdown)
            self.assertIn("terminal acknowledgements | transport failures", markdown)

    def bootstrap(self, root, before, after):
        database = root / "run.db"
        database.write_bytes(b"original")

        def fake_wsl(*args, **kwargs):
            if args[0] == "wslpath":
                return args[-1]
            if args[0] == "bash":
                database.with_suffix(".db.boot").write_bytes(b"prepared")
                return '=> {"bootstrap", "benchboot", 1}'
            self.fail("bootstrap must not replace the original through WSL")

        with (patch.object(bench, "checkpoint_schedule", side_effect=[before, after]),
              patch.object(bench, "wsl", side_effect=fake_wsl)):
            return bench.bootstrap_control_account(root, database, 7777)

    def test_interrupted_bootstrap_retains_input_and_marks_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source.db"
            source.write_bytes(b"original")
            out = root / "run"
            with (patch.object(sys, "argv", ["bench", "--engine", "toast", "--db", str(source), "--out", str(out)]),
                  patch.object(bench, "load_login_script", return_value=None),
                  patch.object(bench, "bootstrap_control_account", side_effect=KeyboardInterrupt),
                  patch.object(bench, "log")):
                with self.assertRaises(KeyboardInterrupt):
                    bench.main()
            self.assertTrue((out / "run.db").is_file())
            self.assertIn("KeyboardInterrupt", json.loads((out / "run.json").read_text())["error"])

    def test_changed_deadline_preserves_original_and_rejected_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with self.assertRaisesRegex(RuntimeError, "changed saved task scheduling"):
                self.bootstrap(root, [["queued", 1787475465, 109290153959993]],
                               [["queued", 1787475465, 416145977]])
            self.assertEqual((root / "run.db").read_bytes(), b"original")
            self.assertEqual((root / "run.db.boot").read_bytes(), b"prepared")
            self.assertFalse(json.loads((root / "bootstrap-schedule.json").read_text())["preserved"])

    def test_dropped_task_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(RuntimeError, "changed saved task scheduling"):
                self.bootstrap(Path(directory), [["suspended", 91, 2000000000, 0]], [])

    def test_a_task_saved_while_reading_is_loaded_as_due_now(self):
        saved = [["interrupted", 7, "interrupted reading task"], ["queued", 9, 1787475465]]
        with tempfile.TemporaryDirectory() as directory:
            self.bootstrap(Path(directory), saved, [["queued", 9, 1787475465], ["suspended", 7, 0, 0]])
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(RuntimeError, "changed saved task scheduling"):
                self.bootstrap(Path(directory), saved, [["queued", 9, 1787475465], ["suspended", 7, 50, 0]])

    def test_unchanged_schedule_accepts_prepared_copy(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            schedule = [["queued", 91, 2000000000]]
            self.bootstrap(root, schedule, schedule)
            self.assertEqual((root / "run.db").read_bytes(), b"prepared")


class BarnDiagnosticLaunchTests(unittest.TestCase):
    def test_runtime_diagnostic_capture_enables_debug_logging(self):
        with tempfile.TemporaryDirectory() as root:
            server = bench.BarnServer(Path(root), Path(root) / "run.db", 7777, Path(sys.executable))
            with (patch.dict(os.environ, {"BARN_RUNTIME_DIAGNOSTICS": "1"}),
                  patch.object(bench.subprocess, "Popen") as launch,
                  patch.object(bench, "wait_port", return_value=0.0)):
                try:
                    server.start()
                    command = launch.call_args.args[0]
                    self.assertIn("--log-level", command)
                    self.assertNotIn("--no-outbound", command)
                    platform = "linux" if sys.platform == "linux" else "windows"
                    self.assertIn(f"barn-{platform}-mongoose-outbound-on", command)
                    self.assertEqual(command[command.index("--log-level") + 1], "debug")
                finally:
                    server.log_file.close()


class LinuxOwnershipTests(unittest.TestCase):
    def check_identity(self, executable, database, expected_signal):
        argv = [bench.TOAST_MOO, database, database + ".new", "7777"]
        raw = b"\0".join(a.encode() for a in argv) + b"\0"
        with (patch.object(sys, "argv", ["cleanup", "12345", bench.TOAST_MOO, "/tmp/this-session/run.db"]),
              patch.object(os, "pidfd_open", return_value=42, create=True) as opened,
              patch.object(os, "readlink", return_value=executable),
              patch.object(os.path, "realpath", return_value=bench.TOAST_MOO),
              patch.object(Path, "read_bytes", return_value=raw),
              patch.object(signal, "pidfd_send_signal", create=True) as sent,
              patch.object(os, "close") as closed):
            if expected_signal:
                exec(bench.STOP_OWNED_TOAST, {})
                sent.assert_called_once_with(42, signal.SIGTERM)
            else:
                with self.assertRaisesRegex(RuntimeError, "refusing to signal"):
                    exec(bench.STOP_OWNED_TOAST, {})
                sent.assert_not_called()
            opened.assert_called_once_with(12345)
            closed.assert_called_once_with(42)

    def test_same_basename_in_another_run_is_not_owned(self):
        self.check_identity(bench.TOAST_MOO, "/tmp/another-session/run.db", False)

    def test_another_executable_is_not_owned(self):
        self.check_identity("/usr/bin/other", "/tmp/this-session/run.db", False)

    def test_exact_owned_process_is_signalled_through_pidfd(self):
        self.check_identity(bench.TOAST_MOO, "/tmp/this-session/run.db", True)


class ScriptedConnection:
    def __init__(self, lines):
        self.lines = iter(lines)
        self.sent = []

    def send_line(self, line):
        self.sent.append(line)

    def read_line(self, deadline):
        return next(self.lines, None)


class ControlResultTests(unittest.TestCase):
    def control(self):
        control = bench.Control.__new__(bench.Control)
        control.conn = ScriptedConnection([])
        control._seq = 0
        return control

    def test_truncated_tagged_result_fails_with_native_output(self):
        output = ['=> {"bp1", ["cycle" -> 3, "velocity" -> {0.499909530400231, ...']
        with patch.object(bench, "bracketed", return_value=output):
            with self.assertRaises(bench.ControlEvalError) as raised:
                self.control().eval('return ["cycle" -> 3];')
        self.assertEqual(raised.exception.native_output, output)
        self.assertIn("could not be parsed", str(raised.exception))

    def test_complete_tagged_map_preserves_typed_values(self):
        output = ['=> {"bp1", ["actor" -> #42, "velocity" -> {0.499909530400231, -0.866077630131976, 0.0}]}']
        with patch.object(bench, "bracketed", return_value=output):
            value, native = self.control().eval('return ["actor" -> #42];')
        self.assertIsInstance(value["actor"], bench.MooObj)
        self.assertEqual(value["velocity"], [0.499909530400231, -0.866077630131976, 0.0])
        self.assertEqual(native, output)


class LoginBracketTests(unittest.TestCase):
    def test_welcome_before_switch_retries_dropped_bracket_commands(self):
        conn = ScriptedConnection([None, bench.SUFFIX_TAG, bench.PREFIX_TAG, bench.SUFFIX_TAG])
        bench.arm_bracket(conn)
        self.assertEqual(conn.sent, [
            f"OUTPUTPREFIX {bench.PREFIX_TAG}", f"OUTPUTSUFFIX {bench.SUFFIX_TAG}", "look",
            f"OUTPUTPREFIX {bench.PREFIX_TAG}", f"OUTPUTSUFFIX {bench.SUFFIX_TAG}", "look",
        ])


class CommandCompletionTests(unittest.TestCase):
    # run_window fixes its deadline before the worker thread starts. The first
    # unacknowledged command stops the worker, so a long window costs nothing,
    # while a short one can expire before the worker sends anything.
    WINDOW = 60.0

    def test_native_completion_waits_for_whole_command_and_ignores_other_players(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "latest.jsonl"
            path.write_bytes(b'{"msg":"player command","stage":"finished"}\n')
            with path.open("rb") as source, path.open("ab", buffering=0) as out:
                trace = bench.BarnCompletions(source, [133, 99])

                def emit(stage, player=133, command=671, **extra):
                    event = dict(msg="player command", player=player, command_id=command,
                                 kind="command", stage=stage, **extra)
                    out.write((json.dumps(event) + "\n").encode())

                emit("received")
                emit("task_started", task_id=2145407352)
                emit("task_finished", task_id=2145407352, state="completed")
                emit("task_started", task_id=2145407353)
                emit("received", 99, 672)
                emit("task_started", 99, 672, task_id=11)
                emit("task_finished", 99, 672, task_id=11, state="killed")
                emit("finished", 99, 672)
                self.assertIsNone(trace.take(133))
                self.assertEqual(trace.take(99), (11, 672))
                emit("task_finished", task_id=2145407353, state="completed")
                self.assertIsNone(trace.take(133))
                emit("finished")
                conn = ScriptedConnection([bench.PREFIX_TAG, "who", bench.SUFFIX_TAG])
                ids = []
                self.assertEqual(trace.command(133, conn, "@who", 1, ids), ["who"])
                self.assertEqual(ids, [2145407353, 671])
                self.assertEqual(conn.sent, ["@who"])
                self.assertEqual(trace.outcomes, {671: "committed", 672: "aborted"})
                self.assertIsNone(trace.take(133))

    def test_native_completion_rejects_missing_root_even_if_another_finished(self):
        with tempfile.TemporaryFile() as source:
            trace = bench.BarnCompletions(source, [2])
            for stage, task in [("received", 0), ("task_started", 4), ("task_started", 5),
                                ("task_finished", 5), ("finished", 0)]:
                trace.event(dict(msg="player command", kind="command", player=2, command_id=1,
                                 stage=stage, task_id=task, state="completed"))
            self.assertNotIn(1, trace.outcomes)

    def test_suffix_alone_is_not_terminal_completion(self):
        conn = ScriptedConnection([bench.PREFIX_TAG, bench.SUFFIX_TAG])
        stats = bench.PlayerStat([bench.ShapeStat()])
        with patch.object(bench, "SHAPES", [("look", "look", 1)]):
            bench.run_window([conn], [random.Random(0)], [stats], self.WINDOW, True, 1)
        self.assertEqual(stats.shapes[0].ok, 0)
        self.assertEqual(stats.shapes[0].fail, 1)
        self.assertIsNotNone(stats.broken)

    def test_terminal_ack_collects_tail_and_ignores_stale_framing(self):
        conn = ScriptedConnection([
            bench.SUFFIX_TAG, "old output", bench.PREFIX_TAG, "before",
            bench.SUFFIX_TAG, "after", bench.SUFFIX_TAG,
            "===BP-DONE=== stale 1 2", "===BP-DONE=== nonce 123 456",
        ])
        task_ids = []
        with patch.object(bench.uuid, "uuid4", return_value=Mock(hex="nonce")):
            body = bench.completed_command(conn, "look", 1, task_ids)
        self.assertEqual(body, ["before", "after"])
        self.assertEqual(task_ids, [123, 456])
        self.assertEqual(conn.sent, ["look", "#$#bench-terminal nonce"])

    def test_warmup_timeout_stops_the_connection(self):
        conn = ScriptedConnection([bench.PREFIX_TAG, bench.SUFFIX_TAG])
        stats = bench.PlayerStat([bench.ShapeStat()])
        with patch.object(bench, "SHAPES", [("look", "look", 1)]):
            bench.run_window([conn], [random.Random(0)], [stats], self.WINDOW, False, 1)
        self.assertIsNotNone(stats.broken)
        self.assertEqual(conn.sent.count("look"), 1)
        self.assertEqual(stats.shapes[0].ok, 0)


class NativeOutcomeTests(unittest.TestCase):
    def test_toast_uses_last_outcome_before_marker_and_requires_complete_stream(self):
        with tempfile.TemporaryDirectory() as directory:
            events = Path(directory) / "toast-outcomes.txt"
            source = ("READY\noutcome 10 0\noutcome 10 2\noutcome 20 0\n"
                      "outcome 10 1\noutcome 21 0\noutcome 11 2\noutcome 22 0\n"
                      "outcome 12 2\noutcome 12 0\noutcome 23 0\n")
            markers = {20: 10, 21: 10, 22: 11, 23: 12}
            events.write_text(source + "incomplete 0\n")
            self.assertEqual(bench.toast_outcomes(events, markers), {21: "aborted", 23: "committed"})
            events.write_text(source)
            with self.assertRaises(ValueError):
                bench.toast_outcomes(events, markers)

    def test_barn_requires_both_the_exact_task_and_finished_command(self):
        with tempfile.TemporaryDirectory() as directory:
            events = Path(directory) / "latest.jsonl"
            records = [
                {"command_id": 1, "stage": "task_finished", "task_id": 20, "state": "killed"},
                {"command_id": 1, "stage": "task_finished", "task_id": 21, "state": "completed"},
                {"command_id": 1, "stage": "finished"},
                {"command_id": 2, "stage": "task_finished", "task_id": 22, "state": "completed"},
            ]
            events.write_text("".join(json.dumps({"msg": "player command", **row}) + "\n" for row in records))
            self.assertEqual(bench.barn_outcomes(events, {20, 22}), {20: "aborted"})


if __name__ == "__main__":
    unittest.main()
