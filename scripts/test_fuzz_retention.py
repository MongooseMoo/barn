"""Exact corpus handoff, provenance, storage bounds and native-work census."""

import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import patch

from fuzz_retention import quarantine, transfer


ROOT = Path(__file__).resolve().parents[1]
FIXTURES = ROOT / "scripts/fixtures/fuzz"
TARGET = "FuzzSourceExecution"
RECORD = b'go test fuzz v1\nstring("return 1;\\n")\n'
# Records retained by run 43127769101's FuzzRestoreVMSnapshotDoesNotPanic lane.
RESTORE_TARGET = "FuzzRestoreVMSnapshotDoesNotPanic"
STALE_RECORD = "01277128c63d7db7567f5052f4f9f9a92e7151a46ba741e8251924657a0f3f35"
CURRENT_RECORD = "000433a45bc8b2db4bc3236bc6ae65f3e3424cbb3d9b5f91d099bc90ebe87a53"


class RetentionTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        previous = Path.cwd()
        os.chdir(self.root)
        self.addCleanup(os.chdir, previous)
        self.retained = self.root / "retained"
        self.cache = self.root / "host-one-cache"
        self.native = self.cache / "fuzz/github.com/MongooseMoo/barn/vm" / TARGET
        self.native.mkdir(parents=True)
        self.lane = self.retained / "vm" / TARGET
        self.digest = hashlib.sha256(RECORD).hexdigest()
        # Retention reads each target's argument count from its real f.Fuzz call.
        Path("vm").mkdir()
        for name in ("fuzz_test.go", "persistence_verify_test.go"):
            shutil.copyfile(ROOT / "vm" / name, Path("vm") / name)

    def run_transfer(self, mode="capture", cache=None, logs=None, head="source-one", campaign=None,
                     target=TARGET, package="./vm"):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            transfer(mode, self.retained, cache or self.cache, package, target,
                     head, "go version test", "profile-digest", logs, campaign)
        return json.loads(output.getvalue())

    def test_a_callback_built_by_a_call_takes_its_value_count_from_the_seed(self):
        # f.Fuzz(rapid.MakeFuzz(...)) has no literal parameter list; Go checks
        # its f.Add seed against the same callback.
        target = "FuzzMapUpdatesPreserveSnapshotsAndInsertionOrder"
        Path("types").mkdir()
        shutil.copyfile(ROOT / "types/map_persistent_test.go", "types/map_persistent_test.go")
        native = self.cache / "fuzz/github.com/MongooseMoo/barn/types" / target
        native.mkdir(parents=True)
        (native / "input").write_bytes(b'go test fuzz v1\n[]byte("\\x00")\n')
        summary = self.run_transfer(target=target, package="./types")
        self.assertEqual((summary["target_values"], summary["retained_records"]), (1, 1))

    def retain_restore_lane_from_run_43127769101(self):
        """Lay out FuzzRestoreVMSnapshotDoesNotPanic's lane as that run retained it:
        a 4-value record from before a3c95e5f and a 5-value one Go accepts."""
        lane = self.retained / "vm" / RESTORE_TARGET
        (lane / "inputs").mkdir(parents=True)
        manifest = {"version": 1, "package": "./vm", "target": RESTORE_TARGET, "records": {}}
        for digest in (STALE_RECORD, CURRENT_RECORD):
            shutil.copyfile(FIXTURES / RESTORE_TARGET / digest, lane / "inputs" / digest)
            manifest["records"][digest] = [{"head": "old", "go": "go", "profile_sha256": "p",
                                            "source": "interesting", "name": digest[:16]}]
        (lane / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        return lane

    def test_replay_snapshot_names_only_validated_native_inputs(self):
        self.retain_restore_lane_from_run_43127769101()
        output = self.root / "outputs"
        with patch.dict(os.environ, GITHUB_OUTPUT=str(output)):
            self.run_transfer("restore", target=RESTORE_TARGET)
        key, name = output.read_text().strip().split("=", 1)
        self.assertEqual(key, "replay")
        self.assertEqual([p.name for p in Path(name).iterdir()], [CURRENT_RECORD])

    def test_restore_replays_only_records_with_the_targets_value_count(self):
        # Go's coordinator skips cache entries failing CheckCorpus ("wrong number
        # of values in corpus entry: 4, want 5"), so they would never be fuzzed.
        self.retain_restore_lane_from_run_43127769101()
        summary = self.run_transfer("restore", target=RESTORE_TARGET)
        native = self.cache / "fuzz/github.com/MongooseMoo/barn/vm" / RESTORE_TARGET
        self.assertEqual([path.name for path in native.iterdir()], [CURRENT_RECORD])
        self.assertEqual(summary["target_values"], 5)
        self.assertEqual(summary["dropped_wrong_value_count"], 1)

    def test_capture_prunes_retained_records_the_target_no_longer_accepts(self):
        lane = self.retain_restore_lane_from_run_43127769101()
        native = self.cache / "fuzz/github.com/MongooseMoo/barn/vm" / RESTORE_TARGET
        native.mkdir(parents=True)
        for digest in (STALE_RECORD, CURRENT_RECORD):
            shutil.copyfile(FIXTURES / RESTORE_TARGET / digest, native / digest)
        logs = self.root / "logs"
        logs.mkdir()
        (logs / "run-001.log").write_text("fuzz: elapsed: 3s, execs: 3 (1/sec), new interesting: 0 (total: 1)\n")
        summary = self.run_transfer(logs=logs, campaign="clean", target=RESTORE_TARGET)
        self.assertEqual([path.name for path in (lane / "inputs").iterdir()], [CURRENT_RECORD])
        self.assertEqual(list(json.loads((lane / "manifest.json").read_text())["records"]), [CURRENT_RECORD])
        self.assertEqual(summary["retained_records"], 1)
        self.assertEqual(summary["dropped_wrong_value_count"], 1)
        self.assertEqual(json.loads((lane / "census.json").read_text()), summary)

    def test_a_target_without_a_readable_fuzz_signature_fails(self):
        (self.native / "input").write_bytes(RECORD)
        with self.assertRaisesRegex(ValueError, "FuzzMissing"):
            self.run_transfer(target="FuzzMissing")

    def test_successful_interesting_and_failing_inputs_restore_on_another_host(self):
        (self.native / "native-name").write_bytes(RECORD)
        failing = Path("vm/testdata/fuzz") / TARGET
        failing.mkdir(parents=True)
        (failing / "go-finding-name").write_bytes(RECORD)
        summary = self.run_transfer()
        self.assertEqual(summary["retained_records"], 1)
        self.assertEqual(summary["per_source"], {"interesting": 1, "testdata": 1})
        manifest = json.loads((self.lane / "manifest.json").read_text())
        origins = manifest["records"][self.digest]
        self.assertEqual({entry["name"] for entry in origins}, {"native-name", "go-finding-name"})
        self.assertEqual({entry["profile_sha256"] for entry in origins}, {"profile-digest"})
        other = self.root / "host-two-cache"
        restored = self.run_transfer("restore", cache=other)
        self.assertEqual(restored["manifest_sha256"], summary["manifest_sha256"])
        self.assertEqual((other / "fuzz/github.com/MongooseMoo/barn/vm" / TARGET / self.digest).read_bytes(), RECORD)
        self.run_transfer(cache=other, head="source-two")
        updated = json.loads((self.lane / "manifest.json").read_text())
        self.assertEqual({origin["head"] for origin in updated["records"][self.digest]}, {"source-one", "source-two"})

    def test_corruption_fails_before_restoring_or_recapturing(self):
        (self.native / "input").write_bytes(RECORD)
        self.run_transfer()
        (self.lane / "inputs" / self.digest).write_bytes(b"corrupt")
        for mode in ("restore", "capture"):
            with self.subTest(mode=mode), self.assertRaisesRegex(ValueError, "digest mismatch"):
                self.run_transfer(mode)

    def test_baseline_finding_is_kept_without_replaying_its_cached_original(self):
        # Actual run 42692025227 found the same seed 75 times during baseline
        # replay. Go's saved input must be unminimized to identify the original.
        record = (ROOT / "db/format/testdata/fuzz/FuzzReadDatabase/6b8992e5372061cb").read_bytes()
        source = Path("vm/testdata/fuzz") / TARGET / "failed"
        source.parent.mkdir(parents=True)
        source.write_bytes(record)
        (self.native / "original").write_bytes(record)
        (self.native / "restored-sha256").write_bytes(record)
        (self.native / "other").write_bytes(RECORD)
        found = self.root / "found"
        quarantine(self.cache, "./vm", TARGET, source, found)
        self.assertEqual((found / "failed").read_bytes(), record)
        self.assertFalse(source.exists())
        self.assertEqual([p.name for p in self.native.iterdir()], ["other"])
        # The workflow's EXIT trap returns saved findings to testdata before
        # capture, so artifacts retain the finding even though replay excludes it.
        source.write_bytes((found / "failed").read_bytes())
        summary = self.run_transfer()
        self.assertEqual(summary["per_source"], {"interesting": 1, "testdata": 1})
        with self.assertRaisesRegex(ValueError, "repeated after quarantine"):
            quarantine(self.cache, "./vm", TARGET, source, found)
        self.assertEqual((found / "failed").read_bytes(), record)

    def test_quarantine_rejects_a_path_outside_the_target(self):
        source = self.root / "unrelated"
        source.write_bytes(RECORD)
        with self.assertRaisesRegex(ValueError, "this target"):
            quarantine(self.cache, "./vm", TARGET, source, self.root / "found")
        self.assertEqual(source.read_bytes(), RECORD)

    def test_native_census_sums_per_campaign_high_water_marks(self):
        logs = self.root / "logs"
        logs.mkdir()
        (logs / "run-001.log").write_text(
            "fuzz: elapsed: 3s, execs: 3 (1/sec), new interesting: 0 (total: 1)\n"
            "fuzz: elapsed: 6s, execs: 9 (2/sec), new interesting: 1 (total: 2)\n"
            "string(\"execs: 999999\")\n")
        (logs / "run-002.log").write_text(
            "fuzz: elapsed: 3s, execs: 4 (1/sec), new interesting: 0 (total: 2)\n")
        summary = self.run_transfer(logs=logs, campaign="finding")
        self.assertEqual(summary["completed_executions"], 13)
        self.assertEqual(summary["campaign"], "finding")
        self.assertEqual(json.loads((self.lane / "census.json").read_text()), summary)
        self.assertEqual((self.lane / "logs/run-001.log").read_bytes(), (logs / "run-001.log").read_bytes())
        # A campaign step that never finished leaves its output empty.
        self.assertIsNone(self.run_transfer(logs=logs, campaign="")["campaign"])

    def test_real_go_statistics_are_counted_without_summing_progress_lines(self):
        raw = (ROOT / "scripts/fixtures/fuzz/42201471629.log").read_text()
        logs = self.root / "logs"
        logs.mkdir()
        (logs / "run-001.log").write_text("\n".join(
            line.split("\t", 2)[-1].split(" ", 1)[-1] for line in raw.splitlines()))
        self.assertEqual(self.run_transfer(logs=logs)["completed_executions"], 6791511)

    def test_zero_measured_work_is_red_but_inputs_and_census_are_preserved(self):
        (self.native / "input").write_bytes(RECORD)
        logs = self.root / "logs"
        logs.mkdir()
        (logs / "run-001.log").write_text("setup failed before fuzzing\n")
        with self.assertRaisesRegex(ValueError, "zero measured"):
            self.run_transfer(logs=logs)
        self.assertEqual((self.lane / "inputs" / self.digest).read_bytes(), RECORD)
        self.assertEqual(json.loads((self.lane / "census.json").read_text())["completed_executions"], 0)

    def test_real_baseline_findings_do_not_masquerade_as_mutation_work(self):
        logs = self.root / "logs"
        logs.mkdir()
        raw = (ROOT / "scripts/fixtures/fuzz/native/42692025227-baseline.log").read_bytes()
        (logs / "run-001.log").write_bytes(raw)
        with self.assertRaisesRegex(ValueError, "zero measured"):
            self.run_transfer(logs=logs, campaign="finding")
        self.assertEqual((self.lane / "logs/run-001.log").read_bytes(), raw)
        census = json.loads((self.lane / "census.json").read_text())
        self.assertEqual(census["completed_executions"], 0)
        self.assertEqual(census["campaign"], "finding")

    def test_storage_exhaustion_does_not_delete_existing_inputs(self):
        (self.native / "input").write_bytes(RECORD)
        self.run_transfer()
        manifest = (self.lane / "manifest.json").read_bytes()
        (self.native / "another").write_bytes(b'go test fuzz v1\nstring("return 2;")\n')
        logs = self.root / "logs"
        logs.mkdir()
        (logs / "run-001.log").write_text("fuzz: elapsed: 3s, execs: 3 (1/sec), new interesting: 0\n")
        limit = len(manifest) + 2 * len(RECORD)
        with patch("fuzz_retention.MAX_BYTES", limit), self.assertRaisesRegex(ValueError, "exceed"):
            self.run_transfer(logs=logs, campaign="clean")
        self.assertEqual((self.lane / "inputs" / self.digest).read_bytes(), RECORD)
        self.assertEqual((self.lane / "manifest.json").read_bytes(), manifest)
        self.assertEqual(list((self.lane / "inputs").iterdir()), [self.lane / "inputs" / self.digest])
        self.assertEqual(json.loads((self.lane / "census.json").read_bytes())["completed_executions"], 3)
        self.assertEqual(self.run_transfer("restore")["retained_records"], 1)

    def test_rotation_archives_a_complete_generation_and_keeps_a_bounded_cache(self):
        for number in range(12):
            (self.native / str(number)).write_bytes(f'go test fuzz v1\nstring("return {number};")\n'.encode())
        archive = self.root / "overflow" / TARGET
        limit = 1250
        with patch("fuzz_retention.MAX_BYTES", limit):
            transfer("capture", self.retained, self.cache, "./vm", TARGET,
                     "head", "go", "profile", overflow=archive)
            active = self.run_transfer("restore", cache=self.root / "next-cache")
        saved = json.loads((archive / "manifest.json").read_bytes())["records"]
        self.assertEqual(len(saved), 12)
        self.assertEqual(set(saved), {path.name for path in (archive / "inputs").iterdir()})
        self.assertTrue(0 < active["retained_records"] < len(saved))
        for digest in saved:
            self.assertEqual(hashlib.sha256((archive / "inputs" / digest).read_bytes()).hexdigest(), digest)
        used = (self.lane / "manifest.json").stat().st_size
        used += sum(path.stat().st_size for path in (self.lane / "inputs").iterdir())
        self.assertLessEqual(used, limit // 2)

    def test_restore_enforces_storage_bound_and_manifest_identity(self):
        (self.native / "input").write_bytes(RECORD)
        self.run_transfer()
        with patch("fuzz_retention.MAX_BYTES", 1), self.assertRaisesRegex(ValueError, "exceed"):
            self.run_transfer("restore")
        path = self.lane / "manifest.json"
        manifest = json.loads(path.read_text())
        manifest["target"] = "FuzzDifferent"
        path.write_text(json.dumps(manifest))
        with self.assertRaisesRegex(ValueError, "identity mismatch"):
            self.run_transfer("restore")

    def test_rejects_non_corpus_input_and_path_traversal(self):
        (self.native / "input").write_bytes(b"private arbitrary file")
        with self.assertRaisesRegex(ValueError, "not a Go fuzz record"):
            self.run_transfer()
        with self.assertRaisesRegex(ValueError, "relative Go package"):
            transfer("capture", self.retained, self.cache, "../vm", TARGET, "h", "g", "p")


if __name__ == "__main__":
    unittest.main()
