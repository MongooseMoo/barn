"""Offline execution of the workflow's real routing and replenishment owner."""

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[1]
CONFIG = {"FUZZ_RUNNER_LABELS": '["self-hosted","Linux","X64","barn-fuzz"]',
          "FUZZ_RUNNER_POLICY_VERIFIED": "true", "FUZZ_MAX_PARALLEL": "2",
          "FUZZ_CONTINUOUS_ENABLED": "true"}
SOURCE = {"id": 10, "event": "workflow_dispatch", "head_branch": "master",
          "path": ".github/workflows/fuzz.yml", "conclusion": "success",
          "display_title": "Nightly fuzz / dedicated-continuous",
          "head_repository": {"full_name": "test/barn"}}
ACCEPTED = [{"name": "Accept discovery cycle", "conclusion": "success"}]
DEDICATED_CYCLE = {"id": 11, "display_title": "Nightly fuzz / dedicated-continuous"}
LEGACY_CYCLE = {"id": 12, "display_title": "Nightly fuzz / legacy"}
COMPARE = "Compare retained public source on Barn and Toast"
WORLDS = "Compare Barn-written worlds in Toast"
# accept() writes the worlds comparison's results with the differ's unless told.
SAME = object()
CROSS_ENGINE = "ToastCrossEngineCheckpoint"
RACES = "RaceHunt"
HUNT = "Hunt data races"
ELLE = "ElleHunt"
ELLE_HUNT = "Hunt isolation anomalies"
RESUME = "Resume retained suspended stacks on the other engine"
CLEAN_BUILTIN_CENSUS = {"newly_zero": [], "newly_covered": []}


def node_binary():
    """Node on PATH, or the runner's bundled Node on a self-hosted runner."""
    node = shutil.which("node")
    if node is None:
        node = str(Path(os.environ["RUNNER_TEMP"]).parents[1] / "externals/node24/bin/node")
    return node


def job(name, conclusion="success", failed=None):
    steps = [{"name": "Upload retained corpus and native evidence", "conclusion": "success"}]
    for step in [failed] if isinstance(failed, str) else failed or []:
        steps.append({"name": step, "conclusion": "failure"})
    return {"name": name, "conclusion": conclusion, "steps": steps}


class ComputeTests(unittest.TestCase):
    def execute(self, method="replenish", env=None, source=None, active=(), latest=10, ref="refs/heads/master",
                jobs=ACCEPTED, cwd=ROOT, event=None):
        harness = r"""
const input = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));
for (const key of Object.keys(process.env)) if (key.startsWith('FUZZ_') || key === 'COMPUTE_MODE' || key === 'CI_RUNNER_LABELS') delete process.env[key];
Object.assign(process.env, input.env);
const calls = [], output = {}, info = [];
const core = {setOutput: (k,v) => output[k] = v, info: message => info.push(message),
 warning: message => info.push(message)};
const context = {repo: {owner:'test',repo:'barn'}, ref:input.ref, runId:20,
 eventName: input.event || {configure: 'workflow_dispatch', successor: 'workflow_dispatch', watchdog: 'schedule'}[input.method] || 'workflow_run',
 payload: {workflow_run:input.source}};
const github = {paginate: async (method,args) => {calls.push(args); return args.run_id ? input.jobs : input.active;}, rest: {actions: {
 listJobsForWorkflowRun: async () => ({}),
 listWorkflowRuns: async args => {calls.push(args); return {data:{workflow_runs:Array.isArray(input.latest)
  ? input.latest : [{id:input.latest, display_title:'Nightly fuzz / dedicated-continuous'}]}};},
 createWorkflowDispatch: async args => calls.push({dispatch:args})
}}};
Promise.resolve().then(() => require(input.module)[input.method]({github,context,core}))
 .then(() => console.log(JSON.stringify({calls,output,info})))
 .catch(error => console.log(JSON.stringify({calls,output,info,error:error.message})));
"""
        result = subprocess.run([node_binary(), "-e", harness], input=json.dumps({
            "method": method, "env": CONFIG if env is None else env,
            "source": SOURCE if source is None else source, "active": list(active),
            "latest": latest, "ref": ref, "jobs": jobs, "event": event,
            "module": str(ROOT / "scripts/fuzz_compute.cjs")}),
            text=True, capture_output=True, check=True, cwd=cwd)
        return json.loads(result.stdout)

    def test_legacy_cannot_route_to_the_workstation(self):
        result = self.execute("configure", {**CONFIG, "COMPUTE_MODE": "legacy",
                                            "CI_RUNNER_LABELS": '["existing-wsl"]'})
        self.assertIn("error", result)
        self.assertEqual(result["output"], {})

    def test_dedicated_requires_explicit_policy_labels_and_master(self):
        env = {**CONFIG, "COMPUTE_MODE": "dedicated-once"}
        result = self.execute("configure", env)
        self.assertEqual(json.loads(result["output"]["runner"])["group"], "barn-bug-discovery")
        for key, value in [("FUZZ_RUNNER_LABELS", ""), ("FUZZ_RUNNER_LABELS", '["self-hosted","barn"]'),
                           ("FUZZ_RUNNER_POLICY_VERIFIED", "false"), ("FUZZ_MAX_PARALLEL", "0"),
                           ("FUZZ_MAX_PARALLEL", "2.5"), ("FUZZ_MAX_PARALLEL", "257")]:
            with self.subTest(key=key, value=value):
                result = self.execute("configure", {**env, key: value})
                self.assertIn("error", result)
                self.assertNotIn("runner", result["output"])
        self.assertIn("error", self.execute("configure", env, ref="refs/heads/topic"))

    def test_dedicated_accepts_each_supported_parallelism(self):
        for value in ("1", "4", "19", "256"):
            with self.subTest(value=value):
                result = self.execute("configure", {**CONFIG, "COMPUTE_MODE": "dedicated-once",
                                                    "FUZZ_MAX_PARALLEL": value})
                self.assertNotIn("error", result)
                self.assertEqual(str(result["output"]["parallel"]), value)

    def test_campaign_selection_is_validated_before_routing(self):
        for selected in ("native-and-toast", "native-only"):
            result = self.execute("configure", {**CONFIG, "COMPUTE_MODE": "dedicated-once", "FUZZ_CAMPAIGN": selected})
            self.assertEqual(result["output"]["campaign"], selected)
        result = self.execute("configure", {**CONFIG, "COMPUTE_MODE": "dedicated-once", "FUZZ_CAMPAIGN": "unknown"})
        self.assertIn("error", result)
        self.assertEqual(result["output"], {})

    def test_controller_dispatches_one_successor_without_variable_api(self):
        result = self.execute()
        self.assertNotIn("error", result)
        dispatches = [call["dispatch"] for call in result["calls"] if "dispatch" in call]
        self.assertEqual(len(dispatches), 1)
        self.assertEqual(dispatches[0]["inputs"], {"compute-mode": "dedicated-continuous",
                                                  "campaign": "native-and-toast"})
        self.assertTrue(all("workflow_id" in call or "dispatch" in call or call.get("run_id") == SOURCE["id"]
                            for call in result["calls"]))

    def test_controller_preserves_native_only_including_after_a_finding(self):
        source = {**SOURCE, "display_title": "Nightly fuzz / dedicated-continuous / native-only"}
        for conclusion in ("success", "failure"):
            with self.subTest(conclusion=conclusion):
                result = self.execute(source={**source, "conclusion": conclusion})
                self.assertNotIn("error", result)
                dispatches = [call["dispatch"] for call in result["calls"] if "dispatch" in call]
                self.assertEqual([dispatch["inputs"] for dispatch in dispatches], [
                    {"compute-mode": "dedicated-continuous", "campaign": "native-only"}])
        for kwargs in ({"env": {**CONFIG, "FUZZ_CONTINUOUS_ENABLED": "false"}},
                       {"active": [DEDICATED_CYCLE]}, {"latest": 11}):
            result = self.execute(source=source, **kwargs)
            self.assertFalse(any("dispatch" in call for call in result["calls"]))

    def test_stop_switch_and_existing_or_newer_cycle_prevent_dispatch(self):
        results = [self.execute(env={**CONFIG, "FUZZ_CONTINUOUS_ENABLED": "false"}),
                   self.execute(active=[DEDICATED_CYCLE]), self.execute(latest=11)]
        self.assertEqual(results[0]["calls"], [])
        for result in results:
            self.assertFalse(any("dispatch" in call for call in result["calls"]))

    def test_nightly_legacy_run_does_not_end_the_continuous_chain(self):
        # The workstation's nightly legacy dispatch is newer than the finished
        # cycle and still running; it uses another pool, so a successor follows.
        result = self.execute(active=[LEGACY_CYCLE], latest=[LEGACY_CYCLE, {**SOURCE}])
        self.assertNotIn("error", result)
        self.assertEqual(len([call for call in result["calls"] if "dispatch" in call]), 1)
        # A newer dedicated dispatch behind a legacy one still prevents it.
        result = self.execute(latest=[LEGACY_CYCLE, DEDICATED_CYCLE, {**SOURCE}])
        self.assertFalse(any("dispatch" in call for call in result["calls"]))

    def test_accepted_cycle_with_a_finding_replenishes(self):
        result = self.execute(source={**SOURCE, "conclusion": "failure"})
        self.assertNotIn("error", result)
        self.assertEqual(len([call for call in result["calls"] if "dispatch" in call]), 1)

    def test_unaccepted_cycle_still_replenishes(self):
        # Q, 2026-11-10: "Restart after any cycle". Controller runs at 11:30,
        # 13:39, 15:48 and 17:59 stopped the chain on unaccepted cycles.
        for jobs in ([], [{"name": "Accept discovery cycle", "conclusion": "failure"}],
                     [{"name": "Accept discovery cycle", "conclusion": "skipped"}]):
            with self.subTest(jobs=jobs):
                result = self.execute(source={**SOURCE, "conclusion": "failure"}, jobs=jobs)
                self.assertNotIn("error", result)
                self.assertEqual(len([call for call in result["calls"] if "dispatch" in call]), 1)
                self.assertIn("(not accepted)", result["info"][-1])

    def successor(self, env=None, **kwargs):
        env = {**CONFIG, "COMPUTE_MODE": "dedicated-continuous", "FUZZ_CAMPAIGN": "native-only",
               "ACCEPT_RESULT": "failure", **(env or {})}
        return self.execute("successor", env=env, **kwargs)

    def test_cycle_submits_its_own_successor_after_any_acceptance(self):
        # Runs 42766490058 and 42897395293 were dispatched by the controller
        # with GITHUB_TOKEN; GitHub created no workflow_run for their
        # completion and the chain stopped. The cycle now submits the next.
        for campaign in ("native-only", "native-and-toast"):
            for acceptance in ("success", "failure", "skipped", "cancelled"):
                with self.subTest(campaign=campaign, acceptance=acceptance):
                    result = self.successor({"FUZZ_CAMPAIGN": campaign, "ACCEPT_RESULT": acceptance})
                    self.assertNotIn("error", result)
                    self.assertEqual(self.dispatches(result),
                                     [{"compute-mode": "dedicated-continuous", "campaign": campaign}])

    def test_successor_respects_stop_switch_and_existing_cycles(self):
        result = self.successor({"FUZZ_CONTINUOUS_ENABLED": "false"})
        self.assertNotIn("error", result)
        self.assertEqual(result["calls"], [])
        # The running cycle itself (runId 20) does not block its successor.
        result = self.successor(active=[{"id": 20, "display_title": "Nightly fuzz / dedicated-continuous"},
                                        LEGACY_CYCLE])
        self.assertEqual(len(self.dispatches(result)), 1)
        result = self.successor(active=[DEDICATED_CYCLE])
        self.assertEqual(self.dispatches(result), [])

    def test_successor_requires_trusted_continuous_dispatch(self):
        for kwargs in ({"env": {"COMPUTE_MODE": "dedicated-once"}}, {"ref": "refs/heads/topic"},
                       {"event": "workflow_run"}, {"env": {"FUZZ_RUNNER_POLICY_VERIFIED": "false"}},
                       {"env": {"FUZZ_CAMPAIGN": "unknown"}}):
            with self.subTest(kwargs=kwargs):
                result = self.successor(**kwargs)
                self.assertIn("error", result)
                self.assertEqual(self.dispatches(result), [])

    def test_successor_job_runs_after_every_cycle_outcome(self):
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        job = fuzz.split("\n  successor:\n")[1]
        self.assertIn("    needs: [route, accept]\n", job)
        self.assertIn("    if: ${{ always() && github.event_name == 'workflow_dispatch' && "
                      "inputs.compute-mode == 'dedicated-continuous' && needs.route.result == 'success' }}", job)
        self.assertIn("    name: Submit continuous successor\n", job)
        self.assertIn("      actions: write\n", job)
        self.assertIn(".successor({github, context, core})", job)

    def test_successor_job_is_not_counted_as_a_lane(self):
        jobs = [job("FuzzA"), job("ToastDifferential", "skipped"),
                {"name": "Submit continuous successor", "conclusion": None, "steps": []}]
        result = self.accept(jobs, {"FuzzA": {"completed_executions": 7, "campaign": "clean"}},
                             outcome=None, campaign="native-only")
        self.assertNotIn("error", result)

    def watchdog(self, ended_minutes_ago=45, title="Nightly fuzz / dedicated-continuous / native-only", **kwargs):
        ended = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - ended_minutes_ago * 60))
        last = {"id": 42750434626, "display_title": title, "status": "completed", "updated_at": ended}
        kwargs.setdefault("latest", [LEGACY_CYCLE, last])
        return self.execute("watchdog", **kwargs)

    @staticmethod
    def dispatches(result):
        return [call["dispatch"]["inputs"] for call in result["calls"] if "dispatch" in call]

    def test_watchdog_resumes_an_accepted_chain_with_its_campaign(self):
        result = self.watchdog()
        self.assertNotIn("error", result)
        self.assertEqual(self.dispatches(result), [{"compute-mode": "dedicated-continuous", "campaign": "native-only"}])
        result = self.watchdog(title="Nightly fuzz / dedicated-continuous")
        self.assertEqual(self.dispatches(result), [{"compute-mode": "dedicated-continuous", "campaign": "native-and-toast"}])

    def test_watchdog_resumes_after_an_unaccepted_cycle(self):
        # Q, 2026-11-10 ("Restart after any cycle").
        for jobs in ([{"name": "Accept discovery cycle", "conclusion": "failure"}],
                     [{"name": "Accept discovery cycle", "conclusion": "skipped"}], []):
            with self.subTest(jobs=jobs):
                result = self.watchdog(jobs=jobs)
                self.assertNotIn("error", result)
                self.assertEqual(self.dispatches(result),
                                 [{"compute-mode": "dedicated-continuous", "campaign": "native-only"}])
                self.assertIn("(not accepted)", result["info"][-1])

    def test_watchdog_leaves_a_live_or_stopped_chain_alone(self):
        cases = {
            "cycle running": {"active": [DEDICATED_CYCLE]},
            "replenish still has time": {"ended_minutes_ago": 5},
            "stopped": {"env": {**CONFIG, "FUZZ_CONTINUOUS_ENABLED": "false"}},
            "no continuous cycle": {"latest": [LEGACY_CYCLE, {"id": 13, "display_title": "Nightly fuzz / dedicated-once"}]},
        }
        for name, kwargs in cases.items():
            with self.subTest(name):
                result = self.watchdog(**kwargs)
                self.assertNotIn("error", result)
                self.assertEqual(self.dispatches(result), [])

    def test_watchdog_runs_only_on_the_master_schedule_with_verified_routing(self):
        for kwargs in ({"event": "workflow_dispatch"}, {"ref": "refs/heads/topic"},
                       {"env": {**CONFIG, "FUZZ_RUNNER_POLICY_VERIFIED": "false"}}):
            with self.subTest(kwargs=kwargs):
                result = self.watchdog(**kwargs)
                self.assertIn("error", result)
                self.assertEqual(self.dispatches(result), [])

    def test_watchdog_never_shares_a_concurrency_group_with_replenish(self):
        controller = (ROOT / ".github/workflows/fuzz-controller.yml").read_text()
        self.assertIn("group: nightly-fuzz-controller-${{ github.event_name }}", controller)
        self.assertIn("    if: github.event_name == 'schedule' && vars.FUZZ_CONTINUOUS_ENABLED == 'true'", controller)

    def accept(self, jobs, lanes, outcome="success", campaign="native-and-toast", memories=None,
               cross_engine="default", builtins=CLEAN_BUILTIN_CENSUS, worlds=SAME, races="default",
               elle="default"):
        """Accept a cycle of jobs. The cross-engine comparison, unless jobs
        names it, is skipped with no results in a native-only cycle and passed
        otherwise; cross_engine is its results outcome (None: no file). The
        worlds comparison's results are written with the differ's unless told."""
        worlds = ("success" if outcome is not None else None) if worlds is SAME else worlds
        if cross_engine == "default":
            cross_engine = None if campaign == "native-only" else "success"
        if not any(entry["name"] == CROSS_ENGINE for entry in jobs):
            jobs = jobs + [job(CROSS_ENGINE, "skipped" if campaign == "native-only" else "success")]
        if not any(entry["name"] == "ToastReadsBarnDatabase" for entry in jobs):
            jobs = jobs + [job("ToastReadsBarnDatabase", "skipped" if campaign == "native-only" else "success")]
        if not any(entry["name"] == RACES for entry in jobs):
            jobs = jobs + [job(RACES, "skipped" if campaign == "native-only" else "success")]
        if not any(entry["name"] == ELLE for entry in jobs):
            jobs = jobs + [job(ELLE, "skipped" if campaign == "native-only" else "success")]
        if elle == "default":
            elle = None if campaign == "native-only" else "success"
        if races == "default":
            races = None if campaign == "native-only" else "success"
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            if races is not None:
                (root / "race-hunt").mkdir()
                (root / "race-hunt/results.json").write_text(json.dumps({"summary": {"outcome": races}}))
            if elle is not None:
                (root / "elle-hunt").mkdir()
                (root / "elle-hunt/results.json").write_text(json.dumps({"summary": {"outcome": elle}}))
            for target, census in lanes.items():
                lane = root / ".fuzz/retained/vm" / target
                lane.mkdir(parents=True)
                (lane / "census.json").write_text(json.dumps({"target": target, **census}))
                if memories and target in memories:
                    (lane / "memory.json").write_text(json.dumps(memories[target]))
            if outcome is not None:
                (root / "fuzz-differential").mkdir()
                (root / "fuzz-differential/results.json").write_text(json.dumps({"summary": {"outcome": outcome}}))
                if builtins is not None:
                    (root / "fuzz-differential/builtin-census.json").write_text(json.dumps(builtins))
            if worlds is not None:
                (root / "toast-reads-barn-db").mkdir()
                (root / "toast-reads-barn-db/results.json").write_text(json.dumps({"summary": {"outcome": worlds}}))
            if cross_engine is not None:
                (root / "fuzz-cross-engine").mkdir()
                (root / "fuzz-cross-engine/results.json").write_text(
                    json.dumps({"summary": {"outcome": cross_engine}}))
            return self.execute("accept", env={**CONFIG, "FUZZ_CAMPAIGN": campaign}, jobs=jobs, cwd=root)

    def test_native_only_accepts_measured_clean_work_and_saved_findings(self):
        for conclusion, failed, campaign in (("success", None, "clean"),
                                             ("failure", "Fuzz FuzzA", "finding")):
            with self.subTest(conclusion=conclusion):
                result = self.accept([job("FuzzA", conclusion, failed), job("ToastDifferential", "skipped")],
                                     {"FuzzA": {"completed_executions": 7, "campaign": campaign}},
                                     outcome=None, campaign="native-only")
                self.assertNotIn("error", result)
                report = json.loads(result["info"][-1])
                self.assertEqual(report["campaign"], "native-only")
                self.assertEqual(report["differential"], "not-run-native-only")

    def test_memory_findings_require_completed_replay_and_other_steps_to_succeed(self):
        target = "FuzzSourceExecution"
        census = {target: {"completed_executions": 10, "campaign": "clean"}}
        for verdict, failed, record in (("healthy", None, "healthy"),
                                         ("finding", "Check source corpus resource lifetimes", "leak")):
            memories = {target: {"verdict": verdict, "records": [{"verdict": record}]}}
            jobs = [job(target, "failure" if failed else "success", failed), job("ToastDifferential")]
            self.assertNotIn("error", self.accept(jobs, census, memories=memories))
            self.assertIn("error", self.accept(jobs, census))
        jobs = [job(target, "failure", "Check source corpus resource lifetimes"), job("ToastDifferential")]
        for memory in ({"verdict": "incomplete", "records": [{"verdict": "inconclusive"}]},
                       {"verdict": "finding", "records": []}):
            self.assertIn("error", self.accept(jobs, census, memories={target: memory}))
        failed_report = job(target, "failure", "Report memory replay findings")
        self.assertIn("error", self.accept([failed_report, job("ToastDifferential")], census,
                         memories={target: {"verdict": "finding", "records": [{"verdict": "leak"}]}}))

    def test_native_only_rejects_missing_work_evidence_and_unexpected_comparison(self):
        good = {"FuzzA": {"completed_executions": 7, "campaign": "clean"}}
        skipped = job("ToastDifferential", "skipped")
        cases = [([job("FuzzA"), skipped], {}, None),
                 ([job("FuzzA"), skipped], {"FuzzA": {"completed_executions": 0, "campaign": "clean"}}, None),
                 ([job("FuzzA", "failure", "Upload retained corpus and native evidence"), skipped], good, None),
                 ([job("FuzzA", "failure", "Open failure issues"), skipped], good, None),
                 ([job("FuzzA", "cancelled"), skipped], good, None),
                 ([job("FuzzA", "failure", "Fuzz FuzzA"), skipped],
                  {"FuzzA": {"completed_executions": 7, "campaign": "infrastructure"}}, None),
                 ([skipped], {}, None),
                 ([job("FuzzA")], good, None),
                 ([job("FuzzA"), job("ToastDifferential")], good, "success"),
                 ([job("FuzzA"), skipped], good, "success")]
        for jobs, lanes, outcome in cases:
            with self.subTest(jobs=jobs, lanes=lanes, outcome=outcome):
                self.assertIn("error", self.accept(jobs, lanes, outcome, campaign="native-only"))

    def test_cycle_with_findings_and_divergence_is_accepted(self):
        jobs = [job("Validate compute routing"), job("FuzzA"), job("FuzzB", "failure", "Fuzz FuzzB"),
                job("ToastDifferential", "failure", COMPARE), {"name": "Accept discovery cycle", "conclusion": None}]
        lanes = {"FuzzA": {"completed_executions": 5, "campaign": "clean"},
                 "FuzzB": {"completed_executions": 9, "campaign": "finding"}}
        self.assertNotIn("error", self.accept(jobs, lanes, "divergence"))
        self.assertNotIn("error", self.accept(jobs[:3] + [job("ToastDifferential")], lanes))
        # A world Toast reads differently fails its own step, alone or with the differ's.
        world = job("ToastReadsBarnDatabase", "failure", WORLDS)
        self.assertNotIn("error", self.accept(jobs[:3] + [job("ToastDifferential"), world], lanes,
                                              worlds="divergence"))
        both = self.accept(jobs[:4] + [world], lanes,
                           "divergence", worlds="divergence")
        self.assertNotIn("error", both)
        self.assertEqual(json.loads(both["info"][-1])["comparisons"]["ToastReadsBarnDatabase"], "divergence")
        cancelled = self.accept(jobs[:3] + [job("ToastDifferential", "cancelled"), world], lanes,
                                outcome=None, worlds="divergence")
        self.assertIn("error", cancelled)
        self.assertEqual(json.loads(cancelled["info"][-1])["comparisons"]["ToastReadsBarnDatabase"], "divergence")

    def test_cross_engine_divergence_is_accepted_and_its_setup_failures_are_not(self):
        lanes = {"FuzzA": {"completed_executions": 5, "campaign": "clean"}}
        base = [job("FuzzA"), job("ToastDifferential")]
        accepted = self.accept(base + [job(CROSS_ENGINE, "failure", RESUME)], lanes, cross_engine="divergence")
        self.assertNotIn("error", accepted)
        self.assertEqual(json.loads(accepted["info"][-1])["comparisons"][CROSS_ENGINE], "divergence")
        cases = {
            "setup": ([job(CROSS_ENGINE, "failure", "Build Barn")], "success"),
            "inconclusive": ([job(CROSS_ENGINE, "failure", RESUME)], "inconclusive"),
            "no results": ([job(CROSS_ENGINE)], None),
            "success with a divergence": ([job(CROSS_ENGINE)], "divergence"),
            "cancelled": ([job(CROSS_ENGINE, "cancelled")], "success"),
        }
        for name, (cross, outcome) in cases.items():
            with self.subTest(name):
                result = self.accept(base + cross, lanes, cross_engine=outcome)
                self.assertIn("error", result)
                self.assertIn(CROSS_ENGINE, result["error"])
        native_only = self.accept([job("FuzzA"), job("ToastDifferential", "skipped")], lanes, outcome=None,
                                  campaign="native-only", cross_engine="success")
        self.assertIn(f"{CROSS_ENGINE}: native-only requires a skipped comparison", native_only["error"])

    def test_hunt_finding_is_accepted_and_an_unfinished_hunt_is_not(self):
        lanes = {"FuzzA": {"completed_executions": 5, "campaign": "clean"}}
        base = [job("FuzzA"), job("ToastDifferential")]
        for hunt, step, key in ((RACES, HUNT, "races"), (ELLE, ELLE_HUNT, "elle")):
            self.assertNotIn("error", self.accept(base + [job(hunt, "failure", step)], lanes, **{key: "finding"}))
            for name, entry, outcome in (("setup", job(hunt, "failure", step), None),
                                         ("no run finished", job(hunt, "failure", step), "inconclusive"),
                                         ("success with a finding", job(hunt), "finding")):
                with self.subTest(name, hunt=hunt):
                    self.assertIn(hunt, self.accept(base + [entry], lanes, **{key: outcome}).get("error", ""))

    def test_hunt_jobs_are_the_ones_accept_judges(self):
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        for key, following, name, step, out in (("races", "isolation", RACES, HUNT, "race-hunt"),
                                                ("isolation", "accept", ELLE, ELLE_HUNT, "elle-hunt")):
            with self.subTest(name):
                hunt = fuzz.split(f"\n  {key}:\n")[1].split(f"\n  {following}:\n")[0]
                self.assertIn(f"\n    name: {name}\n", hunt)
                self.assertIn(f"- name: {step}\n        id: campaign\n", hunt)
                self.assertIn(f'--logs "$RUNNER_TEMP/fuzz-logs" --out {out}', hunt)
                self.assertIn(f"name: fuzz-failure-{name}\n          path: {out}/", hunt)
                self.assertIn("- *failure-reporter", hunt)
                self.assertIn(f"name: fuzz-failure-{name}\n          path: {out}\n", fuzz.split("\n  accept:\n")[1])

    def test_builtin_census_change_rejects_the_cycle(self):
        jobs, lanes = [job("FuzzA"), job("ToastDifferential")], {"FuzzA": {"completed_executions": 5, "campaign": "clean"}}
        for builtins, message in (
                (None, "ToastDifferential: no builtin census"),
                ({"newly_zero": ["trunc"]}, "ToastDifferential: no builtin census"),
                ({"newly_zero": ["trunc"], "newly_covered": []},
                 "builtin census: no compared program or conformance test calls trunc"),
                ({"newly_zero": [], "newly_covered": ["curl"]},
                 "builtin census: curl gained coverage; remove from scripts/fuzz_zero_coverage_builtins.txt")):
            with self.subTest(builtins=builtins):
                result = self.accept(jobs, lanes, builtins=builtins)
                self.assertIn(message, result.get("error", ""))

    def test_incomplete_or_unmeasured_cycle_is_rejected(self):
        good = {"completed_executions": 5, "campaign": "clean"}
        finding = {"completed_executions": 5, "campaign": "finding"}
        cases = {
            "infrastructure": ([job("FuzzA", "failure", "Fuzz FuzzA"), job("ToastDifferential")],
                               {"FuzzA": {"completed_executions": 5, "campaign": "infrastructure"}}, "success"),
            "zero work": ([job("FuzzA"), job("ToastDifferential")],
                          {"FuzzA": {"completed_executions": 0, "campaign": "clean"}}, "success"),
            "missing census": ([job("FuzzA"), job("ToastDifferential")], {}, "success"),
            "cancelled lane": ([job("FuzzA", "cancelled"), job("ToastDifferential")], {"FuzzA": good}, "success"),
            "failed upload": ([job("FuzzA", "failure", "Upload retained corpus and native evidence"),
                               job("ToastDifferential")], {"FuzzA": finding}, "success"),
            "failed reporter": ([{"name": "FuzzA", "conclusion": "failure", "steps": [
                                    {"name": "Fuzz FuzzA", "conclusion": "failure"},
                                    {"name": "Open failure issues", "conclusion": "failure"}]},
                                 job("ToastDifferential")], {"FuzzA": finding}, "success"),
            "no lanes": ([job("ToastDifferential")], {}, "success"),
            "inconclusive differential": ([job("FuzzA"), job("ToastDifferential", "failure", COMPARE)],
                                          {"FuzzA": good}, "inconclusive"),
            "differential setup": ([job("FuzzA"), job("ToastDifferential", "failure", "Build Barn")],
                                   {"FuzzA": good}, None),
            "skipped differential": ([job("FuzzA"), job("ToastDifferential", "skipped")], {"FuzzA": good}, None),
        }
        for name, (jobs, lanes, outcome) in cases.items():
            with self.subTest(name):
                self.assertIn("error", self.accept(jobs, lanes, outcome))
        worlds_cases = {
            "inconclusive worlds": ("failure", WORLDS, "inconclusive"),
            "missing worlds results": ("success", None, None),
            "worlds divergence with a green step": ("success", None, "divergence"),
            "failed worlds upload": ("failure", [WORLDS, "Upload Barn-written world evidence"], "divergence"),
        }
        for name, (conclusion, failed, worlds) in worlds_cases.items():
            with self.subTest(name):
                self.assertIn("error", self.accept([job("FuzzA"), job("ToastDifferential", conclusion, failed)],
                                                   {"FuzzA": good}, "success", worlds=worlds))

    def test_controller_completion_failure_wrong_mode_and_foreign_repo_cannot_replenish(self):
        for field, value in [("event", "workflow_run"), ("conclusion", "cancelled"),
                             ("head_branch", "topic"), ("display_title", "Nightly fuzz / dedicated-once"),
                             ("display_title", "Nightly fuzz / dedicated-continuous / unknown"),
                             ("head_repository", {"full_name": "foreign/barn"})]:
            with self.subTest(field=field):
                result = self.execute(source={**SOURCE, field: value})
                self.assertIn("error", result)
                self.assertEqual(result["calls"], [])

    def test_fuzz_workflow_does_not_trigger_on_itself(self):
        # GitHub refuses to dispatch a workflow whose workflow_run trigger
        # names itself ("cannot listen to itself"); the controller is separate.
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        controller = (ROOT / ".github/workflows/fuzz-controller.yml").read_text()
        self.assertNotIn("workflow_run:", fuzz)
        self.assertIn("name: Nightly fuzz\n", fuzz)
        self.assertIn("workflows: [Nightly fuzz]", controller)
        self.assertNotIn("name: Nightly fuzz\n", controller)

    def test_fuzz_suite_checkouts_use_the_pinned_suite(self):
        # An unpinned checkout took suite main, so suite PR #306's closed
        # feature vocabulary crashed the builtin census with no Barn change.
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        checkouts = re.findall(r"\n      - name: Checkout moo-conformance-tests\n((?:        .*\n|\n)*?)(?=\n      - )",
                               fuzz + "\n      - ")
        self.assertEqual(len(checkouts), 2)
        for block in checkouts:
            with self.subTest(block=block):
                self.assertIn("repository: MongooseMoo/moo-conformance-tests\n", block)
                self.assertIn("ref: ${{ steps.suite.outputs.sha }}\n", block)
        self.assertEqual(fuzz.count("      - id: suite\n        uses: ./.github/actions/conformance-suite-sha # zizmor: ignore[self-repository]"), 2)
        ci = (ROOT / ".github/workflows/ci.yml").read_text()
        self.assertIn("      - id: suite\n        uses: ./.github/actions/conformance-suite-sha\n", ci)
        action = (ROOT / ".github/actions/conformance-suite-sha/action.yml").read_text()
        self.assertIn("sha=$(tr -d '[:space:]' < .github/conformance-suite.sha)\n", action)

    def test_fuzz_corpus_cache_paths_have_no_dot_segment(self):
        # Every matrix package starts with ./; actions/cache rejected
        # .fuzz/retained/./vm/... and saved nothing ("Cache save failed").
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        self.assertIn("package: ./vm,", fuzz)
        self.assertNotIn(".fuzz/retained/${{ matrix.package }}", fuzz)
        self.assertEqual(fuzz.count(".fuzz/retained/**/${{ matrix.target }}/inputs"), 2)

    def test_differential_job_name_is_exactly_its_target(self):
        # Run 42424236943 named the job "ToastDifferential (./scripts,
        # ToastDifferential)", so accept counted it as a lane and missed it.
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        differential = fuzz.split("\n  differential:\n")[1].split("\n  accept:\n")[0]
        self.assertIn("\n    name: ToastDifferential\n", differential)
        self.assertNotIn("\n    strategy:", differential)
        self.assertIn("FUZZ_TARGET: ToastDifferential", differential)
        self.assertIn("FUZZ_PACKAGE: ./scripts", differential)

    def test_cross_engine_job_is_the_comparison_accept_judges(self):
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        cross = fuzz.split("\n  cross-engine:\n")[1].split("\n  races:\n")[0]
        accept = fuzz.split("\n  accept:\n")[1].split("\n  successor:\n")[0]
        self.assertIn(f"\n    name: {CROSS_ENGINE}\n", cross)
        self.assertNotIn("\n    strategy:", cross)
        self.assertIn(f"FUZZ_TARGET: {CROSS_ENGINE}", cross)
        # Its campaign step is the one step accept lets fail, its log is what
        # the failure reporter reads, and its artifact is what accept reads.
        self.assertIn(f"- name: {RESUME}\n        id: campaign\n", cross)
        self.assertIn('tee "$logs/run-001.log"', cross)
        self.assertIn("--out fuzz-cross-engine ", cross)
        self.assertIn(f"name: fuzz-failure-{CROSS_ENGINE}\n          path: fuzz-cross-engine/", cross)
        self.assertIn("- *failure-reporter", cross)
        # Run 51527597777 lost the native runner after restore, before capture.
        # The snapshot is separate from the census used to accept the cycle.
        native = fuzz.split("\n  fuzz:\n")[1].split("\n  differential:\n")[0]
        snapshot = native.index("name: fuzz-replay-FuzzSuspendedStackCheckpoint")
        self.assertLess(native.index("Replay retained corpus"), snapshot)
        self.assertLess(snapshot, native.index("Fuzz ${{ matrix.target }}"))
        self.assertIn("path: ${{ steps.replay.outputs.replay }}", native)
        self.assertIn("pattern: fuzz-corpus-FuzzSuspendedStackCheckpoint", cross)
        self.assertIn("hashFiles('.fuzz/retained/vm/FuzzSuspendedStackCheckpoint/manifest.json') == ''", cross)
        self.assertIn("name: fuzz-replay-FuzzSuspendedStackCheckpoint", cross)
        self.assertNotIn("fuzz-replay", accept)
        self.assertIn(".fuzz/retained/vm/FuzzSuspendedStackCheckpoint/inputs", cross)
        self.assertIn("needs: [route, fuzz, differential, worlds, cross-engine, races, isolation]", accept)
        self.assertIn(f"name: fuzz-failure-{CROSS_ENGINE}\n          path: fuzz-cross-engine\n", accept)
        compute = (ROOT / "scripts/fuzz_compute.cjs").read_text()
        self.assertIn(f"{{name: '{CROSS_ENGINE}', step: '{RESUME}',\n   results: 'fuzz-cross-engine/results.json'}}",
                      compute)

    def test_builtin_census_is_written_into_the_uploaded_evidence(self):
        fuzz = (ROOT / ".github/workflows/fuzz.yml").read_text()
        differential = fuzz.split("\n  differential:\n")[1].split("\n  accept:\n")[0]
        census = differential.index("scripts/fuzz_builtin_census.py")
        self.assertLess(differential.index(f"name: {COMPARE}"), census)
        self.assertLess(census, differential.index("name: Upload differential evidence"))
        self.assertIn("--out fuzz-differential", differential[census:])
        self.assertIn("repository: MongooseMoo/moo-conformance-tests", differential)

    def test_changed_dedicated_configuration_prevents_replenishment(self):
        result = self.execute(env={**CONFIG, "FUZZ_RUNNER_LABELS": ""})
        self.assertIn("error", result)
        self.assertEqual(result["calls"], [])

    def test_every_discovery_job_requires_the_server_group(self):
        for workflow in ("fuzz.yml", "fuzz-controller.yml"):
            text = (ROOT / ".github/workflows" / workflow).read_text()
            self.assertNotIn("CI_RUNNER_LABELS", text)
            # Check every runs-on, including control jobs, so adding a job with
            # a workstation selector fails the existing PR test command.
            selectors = re.findall(r"^    runs-on:(.*(?:\n      [^\n]+)*)", text, re.M)
            self.assertTrue(selectors)
            for selector in selectors:
                self.assertIn(selector, (
                    "\n      group: barn-bug-discovery\n      labels: [self-hosted, Linux, X64, barn-fuzz]",
                    " ${{ fromJSON(needs.route.outputs.runner) }}"))
        self.assertFalse((ROOT / "scripts/install-nightly-fuzz-task.ps1").exists())

    def test_lane_minutes_and_workers_fit_the_fuzz_guest(self):
        # Four lanes at -parallel=6 kept the 24-vCPU guest at load 40, and six
        # lanes added at most 6 new inputs per 30 minutes and never found a bug.
        text = (ROOT / ".github/workflows/fuzz.yml").read_text()
        lanes = dict(re.findall(r"^          - \{ package: \S+, target: (\w+), minutes: (\d+) \}$", text, re.M))
        saturated = {"FuzzTCPReadInput", "FuzzSuspensionCompletionHistory",
                     "FuzzMapUpdatesPreserveSnapshotsAndInsertionOrder", "FuzzStructuredParseFormatRoundTrip",
                     "FuzzVerifyProgram", "FuzzParseHTTPChunkedBody",
                     "FuzzParseHTTPChunkedBodyValidEncoding"}
        self.assertEqual(len(lanes), text.count("          - { package: "))
        for target, minutes in lanes.items():
            self.assertEqual(int(minutes), 5 if target in saturated else 30, target)
        # CampaignStepTests runs the step itself for the deadline and -parallel.
        self.assertIn("FUZZ_MINUTES: ${{ matrix.minutes }}", text)
        self.assertNotIn("1800", text)
        # The last attempt may run its remaining time plus the 600 s go test
        # grace; the job limit must still cover setup and evidence upload.
        fuzz = text.split("\n  fuzz:\n")[1].split("\n  differential:\n")[0]
        limit = int(re.search(r"^    timeout-minutes: (\d+)$", fuzz, re.M)[1])
        self.assertGreaterEqual(limit, max(map(int, lanes.values())) + 10 + 5)

    def test_every_native_fuzz_target_has_a_lane(self):
        text = (ROOT / ".github/workflows/fuzz.yml").read_text()
        lanes = set(re.findall(r"^          - \{ package: \./(\S+), target: (\w+), ", text, re.M))
        files = subprocess.run(["git", "ls-files", "*_test.go"], cwd=ROOT, check=True,
                               capture_output=True, text=True).stdout.split()
        targets = {(str(Path(name).parent.as_posix()), target) for name in files
                   for target in re.findall(r"^func (Fuzz\w+)\(\w+ \*testing\.F\)", (ROOT / name).read_text(encoding="utf-8"), re.M)}
        self.assertIn(("engine", "FuzzForcedRetryEquivalence"), targets)
        self.assertEqual(lanes, targets)

    def test_campaign_keeps_the_original_seed_for_quarantine(self):
        text = (ROOT / ".github/workflows/fuzz.yml").read_text()
        self.assertIn("-fuzzminimizetime=0", text)
        self.assertIn("scripts/fuzz_retention.py quarantine", text)


if __name__ == "__main__":
    unittest.main()
