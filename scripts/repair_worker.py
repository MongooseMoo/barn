"""Consume the Barn repair queue from the trusted WSL runner machine."""

import argparse
import json
import os
from pathlib import Path
import pwd
import re
import subprocess
import tempfile
import time
from urllib.error import URLError

from repair_authority import (ACTIONS_BOT, BARN, WORKER_BOT, approved_comments, authorized_item,
                              bot, current_label_actor, pages, writer)
from repair_provider import classify
from repair_publisher import PublisherToken

from repair_completion import ChecksFailed, companion_pull, finish_companion, wait_for_repair_checks


SUITE = "MongooseMoo/moo-conformance-tests"
STAGES = ("conformance", "repair", "investigation")
# Times the worker sends a change scripts/fuzz_red_green.py rejects back to
# the Codex session that wrote it, before the PR exists.
RED_GREEN_ROUNDS = 2
# Follow-up commits Codex may push onto its PR after required checks fail.
CHECK_ROUNDS = 3
# queue_repair's verdict when a red PR went back to Codex: the conformance
# request stays queued so the stage reruns on the new head.
SENT_BACK = "sent-back"
FAILING_INPUTS = re.compile(r"Failing inputs: https://github\.com/MongooseMoo/barn/actions/runs/(\d+)/artifacts/(\d+)")
FUZZ_TARGET = re.compile(r"^Target: .*/(\w+)$", re.M)
EXACT_RECORD = re.compile(r"^Exact failing record [^\n]*\n`{3,}base64$", re.M)
ACTIONS_JOB = re.compile(r"/actions/runs/(\d+)/job/(\d+)")
RESULT = {
    "type": "object",
    "properties": {key: {"type": "string"} for key in ("outcome", "title", "evidence")},
    "required": ["outcome", "title", "evidence"],
    "additionalProperties": False,
}
PUBLISHER_TOKEN = None


def run(*args, cwd=None, user=None, data=None, timeout=120, cache=None):
    options = {}
    if user:
        account = pwd.getpwnam(user)
        home = account.pw_dir
        options = {
            "user": account.pw_uid, "group": account.pw_gid, "extra_groups": [],
            "env": {"HOME": home, "USER": user, "LOGNAME": user, "LANG": "C.UTF-8",
                    "PATH": "/usr/local/libexec/barn-codex:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin",
                    "GIT_TERMINAL_PROMPT": "0", "TOAST_MOO": "/usr/local/libexec/barn-codex/moo"},
        }
        if cache:
            options["env"].update(GOCACHE=str(cache / "go-build"), GOPATH=str(cache / "go"),
                                  UV_CACHE_DIR=str(cache / "uv"),
                                  UV_PROJECT_ENVIRONMENT=str(cache / "conformance"),
                                  CONFORMANCE_ENV=str(cache / "conformance"))
    elif PUBLISHER_TOKEN and args[0] in {"gh", "git"}:
        options = {"env": {**os.environ, "GH_TOKEN": PUBLISHER_TOKEN.get(),
                           "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null"}}
    result = subprocess.run(args, cwd=cwd, input=data, text=True, check=True,
                            capture_output=True, timeout=timeout, **options)
    return result.stdout


def tail(text, count):
    return "\n".join((text or "").strip().splitlines()[-count:])


def failure_message(error):
    """One log line for a failed stage. A command shows its first three
    arguments (later ones can hold a whole comment body) and the end of its
    stderr; the publisher token is only ever in the environment."""
    if isinstance(error, subprocess.CalledProcessError):
        reason = " | ".join(tail(error.stderr, 3).splitlines())
        return f"{' '.join(map(str, error.cmd[:3]))} exited {error.returncode}: {reason}"
    return f"{type(error).__name__}: {error}"


def api(path, *args):
    output = run("gh", "api", path, *args)
    return json.loads(output) if output else None


def label(number, name, add):
    endpoint = f"repos/{BARN}/issues/{number}/labels"
    if add:
        api(endpoint, "-X", "POST", "-f", f"labels[]={name}")
    elif name in {entry["name"] for entry in api(endpoint)}:
        api(f"{endpoint}/{name}", "-X", "DELETE", "--silent")


def git(directory, *args, user=None, data=None):
    return run("git", "-c", "core.hooksPath=/dev/null", *args, cwd=directory, user=user, data=data)


def clone(directory, repository, branch, user=None):
    git(directory.parent, "clone", "--quiet", "--branch", branch,
        f"https://github.com/{repository}.git", str(directory), user=user)


def codex_profile(home):
    # The managed harness listens and connects on 127.0.0.1. The proxy also
    # lets Go and uv restore build dependencies in the disposable checkout.
    domains = ("127.0.0.1", "proxy.golang.org", "sum.golang.org", "storage.googleapis.com",
               "pypi.org", "files.pythonhosted.org")
    allowlist = ",".join(f'{json.dumps(domain)}="allow"' for domain in domains)
    credentials = json.dumps(str(Path(home) / ".codex" / "auth.json"))
    return (
        # The ChatGPT app connectors (codex_apps: GitHub, Gmail, Drive, ...)
        # run on OpenAI's side, past the network allowlist, and include GitHub
        # writes such as merge_pull_request. The worker owns GitHub writes.
        "--disable", "apps",
        "-c", 'forced_login_method="chatgpt"',
        "-c", 'default_permissions="barn"',
        "-c", 'permissions.barn.extends=":workspace"',
        "-c", "features.network_proxy=true",
        "-c", "permissions.barn.network.enabled=true",
        "-c", f"permissions.barn.network.domains={{{allowlist}}}",
        "-c", f'permissions.barn.filesystem={{{credentials}="deny"}}',
    )


def fetch_inputs(item, work, account):
    """Download an artifact-only fuzz issue's failing inputs into work/artifact.

    Codex has no GitHub credential, so the worker fetches them with the
    publisher token, as managed_proof() fetches its evidence. Returns what
    finding.json says about them, or None when the issue needs no download.
    """
    body = item.get("body") or ""
    inputs, target = FAILING_INPUTS.search(body), FUZZ_TARGET.search(body)
    if not inputs or not target or EXACT_RECORD.search(body):
        return None
    destination = work / "artifact"
    try:
        run("gh", "run", "download", inputs[1], "--repo", BARN, "--name", f"fuzz-failure-{target[1]}",
            "--dir", str(destination), timeout=300)
    except subprocess.SubprocessError as error:
        reason = tail(getattr(error, "stderr", None), 1) or str(error)
        return f"unavailable: {reason}"
    for directory, _, files in os.walk(destination):
        for path in (directory, *(os.path.join(directory, name) for name in files)):
            os.chown(path, account.pw_uid, account.pw_gid)
    return "../artifact/"


def thread_id(stream):
    """The session id from `codex exec --json`: its thread.started event."""
    for line in stream.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if isinstance(event, dict) and event.get("type") == "thread.started":
            return event.get("thread_id")
    return None


def codex_turn(command, work, barn, user, data, cache):
    """Run one Codex exec or resume; return (result, stream).

    A run that leaves no result returns the provider outcome with retry_at,
    a key Codex's own result schema cannot carry.
    """
    output = work / "result.json"
    if output.exists():
        output.unlink()
    try:
        stream = run(*command, cwd=barn, user=user, data=data, timeout=10800, cache=cache)
    except subprocess.CalledProcessError as error:
        reason, reset = classify(error.stdout or "", "codex")
        return {"outcome": reason, "retry_at": reset}, ""
    if not output.is_file():
        reason, reset = classify(stream, "codex")
        return {"outcome": reason, "retry_at": reset}, stream
    return json.loads(run("/usr/bin/cat", str(output), user=user)), stream


def commit_all(directory, user, message):
    paths = git(directory, "ls-files", "--others", "--exclude-standard", "-z", user=user).split("\0")[:-1]
    if paths:
        git(directory, "--literal-pathspecs", "add", "--", *paths, user=user)
    git(directory, "-c", "user.name=Barn repair", "-c", "user.email=actions@users.noreply.github.com",
        "commit", "-q", "-a", "--allow-empty", "-m", message, user=user)


def red_green(resume, barn, user, cache, baseline, result, stream):
    """Hold a Barn patch to CI's scripts/fuzz_red_green.py before any PR exists.

    A rejected change goes back to the same Codex session with the script's
    output, at most RED_GREEN_ROUNDS times; then the result is unresolved.
    """
    session = thread_id(stream)
    base = git(barn, "merge-base", "origin/master", baseline, user=user).strip()
    for attempt in range(RED_GREEN_ROUNDS + 1):
        commit_all(barn, user, result["title"].strip() or "Codex repair")
        try:
            run("python3", "scripts/fuzz_red_green.py", "--base", base, cwd=barn, user=user, cache=cache,
                timeout=900)
            return result
        except subprocess.CalledProcessError as error:
            output = tail((error.stdout or "") + (error.stderr or ""), 100)
        if attempt == RED_GREEN_ROUNDS or session is None:
            return {"outcome": "unresolved", "title": result["title"], "evidence": (
                f"{result['evidence'].rstrip()}\n\nCI's scripts/fuzz_red_green.py --base {base} still rejects "
                f"the change after {attempt} follow-up round(s):\n```\n{output}\n```")}
        feedback = (f"CI's scripts/fuzz_red_green.py rejects your change:\n```\n{output}\n```\n"
                    "Fix the change (remove an input that passes on the base, or fix it) "
                    "and return the result again.")
        result, _ = resume(session, feedback)
        if result["outcome"] != "patch":
            return result


def proposal(root, stage, number, report, user, codex):
    account = pwd.getpwnam(user)
    with tempfile.TemporaryDirectory(dir=account.pw_dir, prefix="job-") as temp:
        work = Path(temp)
        os.chown(work, account.pw_uid, account.pw_gid)
        barn = work / "barn"
        suite = work / "moo-conformance-tests"
        cache = work / "cache"
        clone(barn, BARN, "master", user=user)
        if stage in {"conformance", "repair-checks"}:
            pr = report["pull"]
            git(barn, "fetch", "origin", f"refs/pull/{number}/head", user=user)
            head = pr["merge_commit_sha"] if pr["merged"] else pr["head"]["sha"]
            git(barn, "checkout", "--detach", head, user=user)
        if stage in {"repair", "conformance", "repair-checks"}:
            run("go", "mod", "download", cwd=barn, user=user, cache=cache, timeout=300)
            clone(suite, SUITE, "main", user=user)
            git(suite, "submodule", "update", "--init", "--recursive", user=user)
            # The frozen suite includes a Git dependency. Fetch it before the model's network sandbox.
            run("uv", "sync", "--frozen", "--no-python-downloads", cwd=suite, user=user,
                cache=cache, timeout=300)
        if stage == "repair":
            artifact = fetch_inputs(report["item"], work, account)
            if artifact:
                report = {**report, "artifact": artifact}
        baseline = git(barn, "rev-parse", "HEAD", user=user).strip()
        prompt = (root / ".github" / "repair-prompts" / f"{stage}.md").read_text(encoding="utf-8")
        for name, contents in (("finding.json", report), ("result-schema.json", RESULT)):
            with (work / name).open("x", encoding="utf-8") as output:
                os.fchmod(output.fileno(), 0o600)
                os.fchown(output.fileno(), account.pw_uid, account.pw_gid)
                json.dump(contents, output)
        profile = ("-a", "never", *codex_profile(account.pw_dir))
        result_flags = ("--json", "--output-schema", str(work / "result-schema.json"),
                        "--output-last-message", str(work / "result.json"))

        def resume(session, feedback):
            return codex_turn((codex, *profile, "exec", "resume", *result_flags, session, "-"),
                              work, barn, user, feedback, cache)

        result, stream = codex_turn((codex, *profile, "exec", "--add-dir", str(work), *result_flags, "-"),
                                    work, barn, user, prompt, cache)
        target = suite if stage == "conformance" else barn
        if result["outcome"] == "patch" and target == barn:
            result = red_green(resume, barn, user, cache, baseline, result, stream)
        if result["outcome"] not in {"patch", "test"}:
            return result, "", baseline
        base = baseline if target == barn else "origin/main"
        paths = git(target, "ls-files", "--others", "--exclude-standard", "-z", user=user).split("\0")[:-1]
        if paths:
            git(target, "--literal-pathspecs", "add", "--intent-to-add", "--", *paths, user=user)
        patch = git(target, "diff", "--no-ext-diff", "--binary", base, "--", user=user)
        if not patch:
            raise ValueError("The worker reported a change but left an empty diff")
        return result, patch, baseline


def open_pr(repository, branch, base, result, patch, number, expected=None, tested_head=None, follow_up=False):
    """Open a PR for patch, or with follow_up add it as a commit on the open
    PR's branch, on top of expected."""
    owner = repository.split("/")[0]
    existing = api(f"repos/{repository}/pulls?state=open&head={owner}:{branch}")
    if follow_up and not existing:
        raise ValueError(f"No open pull request on {branch} to follow up")
    if existing and not follow_up:
        if tested_head and f"<!-- barn-tested-head: {tested_head} -->" not in (existing[0]["body"] or ""):
            raise ValueError("The existing conformance PR has no result for the current Barn head")
        return existing[0]["number"]
    with tempfile.TemporaryDirectory(prefix="barn-publish-") as temp:
        directory = Path(temp) / "repository"
        clone(directory, repository, branch if follow_up else base)
        tip = git(directory, "rev-parse", "HEAD").strip()
        if expected and tip != expected:
            git(directory, "merge-base", "--is-ancestor", expected, tip)
            git(directory, "checkout", "--detach", expected)
        git(directory, "apply", "--index", "--binary", "-", data=patch)
        if repository == SUITE:
            allow = "src/moo_conformance/_db/startup/startup-fixtures.sha256"
            for change in git(directory, "diff", "--cached", "--name-status").splitlines():
                status, path = change.split("\t", 1)
                if path == allow or (status == "A" and path.startswith(("src/moo_conformance/_tests/", "src/moo_conformance/_db/"))):
                    continue
                raise ValueError("The conformance proposal changes a file outside the test additions")
        git(directory, "-c", "user.name=Barn repair", "-c", "user.email=actions@users.noreply.github.com",
            "commit", "-m", result["title"].strip())
        ref = f"refs/heads/{branch}"
        if not follow_up and git(directory, "ls-remote", "--heads", "origin", ref).strip():
            git(directory, "fetch", "origin", ref)
            fresh_tree = git(directory, "rev-parse", "HEAD^{tree}")
            if git(directory, "rev-parse", "FETCH_HEAD^{tree}") != fresh_tree:
                raise ValueError("A previous attempt left a different change on the repair branch")
        else:
            # A follow-up push is a fast-forward of expected; a branch that
            # moved past it is refused by the remote.
            git(directory, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
                "push", "origin", f"HEAD:{ref}")
    if follow_up:
        return existing[0]["number"]
    body = result["evidence"].strip()
    body += f"\n\nFrom {BARN}#{number}." if repository == SUITE else f"\n\nFixes #{number}."
    if tested_head:
        body += f"\n\n<!-- barn-tested-head: {tested_head} -->"
    args = ["-X", "POST", "-f", f"head={branch}", "-f", f"base={base}",
            "-f", f"title={result['title']}", "-f", f"body={body}"]
    pr = api(f"repos/{repository}/pulls", *args)
    if repository == BARN and branch.startswith("codex/"):
        label(pr["number"], "automatic-fix", True)
    return pr["number"]


def managed_proof(number, head, suite_head, destination):
    response = api(f"repos/{BARN}/actions/workflows/repair-proof.yml/dispatches", "-X", "POST",
                   "-f", "ref=master", "-F", "return_run_details=true",
                   "-f", f"inputs[pr]={number}", "-f", f"inputs[barn_head]={head}",
                   "-f", f"inputs[suite_head]={suite_head}")
    run_id = (response or {}).get("workflow_run_id")
    if not isinstance(run_id, int):
        raise ValueError("GitHub did not return a managed proof run id")
    print(f"Repair #{number}: managed proof https://github.com/{BARN}/actions/runs/{run_id}", flush=True)
    # Each request can renew its installation token while the accepted run
    # waits for a runner or executes. The receipt remains the same.
    deadline = time.monotonic() + 7200
    while True:
        result = api(f"repos/{BARN}/actions/runs/{run_id}")
        status = result["status"]
        if status == "completed":
            conclusion = result["conclusion"]
            if conclusion != "success":
                raise ValueError(f"Managed proof run {run_id} completed with {conclusion}")
            break
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise ValueError(f"Managed proof run {run_id} was still {status} after two hours")
        time.sleep(min(30, remaining))
    run("gh", "run", "download", str(run_id), "--repo", BARN, "--name", "conformance-evidence",
        "--dir", str(destination))
    evidence = destination / "conformance-evidence.json"
    if not evidence.is_file():
        raise ValueError("The managed proof run did not publish conformance evidence")
    return evidence


def failed_log(urls):
    """The last 200 lines of each failed Actions job, fetched as the publisher."""
    sections = []
    for url in urls:
        job = ACTIONS_JOB.search(url)
        if not job:
            sections.append(f"{url}: not a GitHub Actions job; no log")
            continue
        try:
            log = tail(run("gh", "run", "view", job[1], "--repo", BARN, "--job", job[2], "--log-failed",
                           timeout=300), 200)
        except subprocess.SubprocessError as error:
            log = f"log unavailable: {failure_message(error)}"
        sections.append(f"{url}\n{log}")
    return "\n\n".join(sections)


def send_back(args, pr, urls, commits):
    """Give a Codex PR whose required checks failed back to Codex on its branch.

    Claude PRs are followed by their own workflow run. After CHECK_ROUNDS
    follow-up commits the PR is parked with one comment, as before.
    """
    number = pr["number"]
    branch = pr["head"]["ref"]
    if not branch.startswith("codex/"):
        return False
    log = failed_log(urls)
    if commits > CHECK_ROUNDS:
        body = (f"Required checks still fail after {CHECK_ROUNDS} Codex follow-up rounds.\n\n"
                "Failing checks:\n" + "\n".join(f"- {url}" for url in urls) +
                f"\n\nLast log lines:\n```\n{tail(log, 60)}\n```")
        api(f"repos/{BARN}/issues/{number}/comments", "-X", "POST", "-f", f"body={body}")
        return False
    report = {"pull": pr, "failed_checks": urls, "failed_log": log, "round": commits}
    result, patch, head = proposal(args.root, "repair-checks", number, report, args.user, args.codex)
    print(f"repair-checks #{number}: {result['outcome']}", flush=True)
    if result["outcome"] != "patch":
        return False
    open_pr(BARN, branch, "master", result, patch, number, expected=head, follow_up=True)
    # The companion suite PR names the old head; the conformance stage writes
    # it again, so its branch goes too (open_pr refuses a different tree there).
    companion = companion_pull(api, number)
    if companion:
        api(f"repos/{SUITE}/pulls/{companion['number']}", "-X", "PATCH", "-f", "state=closed")
        api(f"repos/{SUITE}/git/refs/heads/barn-fix/pr-{number}", "-X", "DELETE", "--silent")
    label(number, "codex-conformance", True)
    return SENT_BACK


def queue_repair(args, pr, suite_pr=None):
    number = pr["number"]
    head = pr["head"]["sha"]
    suite_head = None
    root = args.root
    with tempfile.TemporaryDirectory(prefix="barn-scope-") as temp:
        workspace = Path(temp)
        directory = workspace / "barn"
        clone(directory, BARN, "master")
        git(directory, "fetch", "origin", f"refs/pull/{number}/head")
        if git(directory, "rev-parse", "FETCH_HEAD").strip() != head:
            print(f"Repair #{number}: the Barn head moved before validation", flush=True)
            return False
        base = git(directory, "merge-base", "HEAD", head).strip()
        commits = int(git(directory, "rev-list", "--count", f"{base}..{head}").strip())
        scope_args = ["--base", base, "--head", head]
        try:
            run("python3", str(root / "scripts" / "automatic_fix_scope.py"),
                *scope_args, cwd=directory)
        except subprocess.CalledProcessError as error:
            if error.returncode != 1:
                raise
            if suite_pr is None:
                return False
            suite_head = api(f"repos/{SUITE}/pulls/{suite_pr}")["head"]["sha"]
            try:
                evidence = managed_proof(number, head, suite_head, workspace)
                run("python3", str(root / "scripts" / "automatic_fix_scope.py"), *scope_args,
                    "--suite-head", suite_head, "--conformance-evidence", str(evidence), cwd=directory)
            except ValueError as error:
                print(f"Repair #{number}: {error}", flush=True)
                return False
            except subprocess.SubprocessError:
                print(f"Repair #{number}: no accepted managed proof", flush=True)
                return False
    try:
        verdict = wait_for_repair_checks(api, number, head, suite_head)
    except ChecksFailed as error:
        print(str(error), flush=True)
        return send_back(args, pr, error.urls, commits)
    except ValueError as error:
        print(str(error), flush=True)
        return False
    if verdict != "ready":
        print(f"Repair #{number}: already {verdict}", flush=True)
        return True
    response = api("graphql", "-f", "query=mutation($id:ID!,$head:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$head}){mergeQueueEntry{id}}}",
                   "-f", f"id={pr['node_id']}", "-f", f"head={head}")
    print(f"Repair #{number}: {response['data']['enqueuePullRequest']['mergeQueueEntry']['id']}", flush=True)
    return True


def finish_closed_companion(number):
    try:
        print(finish_companion(api, number), flush=True)
    except (ValueError, subprocess.SubprocessError) as error:
        print(f"Repair #{number}: {error}", flush=True)
        label(number, "needs-decision", True)


def process(args, stage, item):
    number = item["number"]
    label(number, "codex-running", True)
    report = {"item": item, "comments": list(approved_comments(api, number))}
    if stage == "conformance":
        report["pull"] = api(f"repos/{BARN}/pulls/{number}")
        # A merged repair with a published companion only needs completion.
        # Include closed companions so a concurrent merge cannot restart
        # test generation when the existing handoff reaches the worker.
        if report["pull"]["merged"] and companion_pull(api, number, state="all"):
            finish_closed_companion(number)
            return True
    elif stage == "repair":
        for branch in (f"codex/issue-{number}", f"claude/issue-{number}"):
            existing = api(f"repos/{BARN}/pulls?state=open&head=MongooseMoo:{branch}")
            if existing:
                label(existing[0]["number"], "codex-conformance", True)
                return True
    result, patch, head = proposal(args.root, stage, number, report, args.user, args.codex)
    outcome = result["outcome"]
    print(f"{stage} #{number}: {outcome}", flush=True)
    attention = "needs-decision" if stage == "conformance" else "repair-needs-attention"
    if outcome == "unknown":
        label(number, attention, True)
        return True
    # A Codex policy block goes to Claude, as an outage does, unless Claude
    # already failed on this item (#1124 sat two days on a Codex cyber-policy
    # refusal with no repair).
    if outcome in {"policy-block", "usage-limit", "authentication", "provider-unavailable"}:
        if outcome != "policy-block":
            print(f"Codex availability: {outcome}, reset {result['retry_at'] or 'unknown'}", flush=True)
            if result["retry_at"].isdigit():
                args.retry_at = int(result["retry_at"])
        labels = {item["name"] for item in api(f"repos/{BARN}/issues/{number}/labels")}
        if "claude-unavailable" in labels and outcome == "policy-block":
            label(number, attention, True)
            return True
        if "claude-unavailable" not in labels:
            label(number, "codex-unavailable", True)
            label(number, f"codex-{stage}", False)
            workflow = "alarm-investigate.yml" if stage == "investigation" else "claude-fix.yml"
            fields = ["-f", "ref=master", "-f", f"inputs[issue_number]={number}", "-f", "inputs[provider]=claude"]
            if stage == "conformance":
                fields.extend(("-f", "inputs[stage]=conformance"))
            try:
                api(f"repos/{BARN}/actions/workflows/{workflow}/dispatches", "-X", "POST", *fields)
            except subprocess.CalledProcessError:
                label(number, f"codex-{stage}", True)
                raise
            return True
        return False
    label(number, "codex-unavailable", False)
    label(number, "claude-unavailable", False)
    if stage == "conformance" and outcome in {"test", "not-observable", "already-covered", "toast-disagrees"}:
        pr = api(f"repos/{BARN}/pulls/{number}")
        current = pr["merge_commit_sha"] if pr["merged"] else pr["head"]["sha"]
        if current != head:
            raise ValueError("Repair head changed during conformance; rerun for the current head")
        if outcome == "test":
            suite_pr = open_pr(SUITE, f"barn-fix/pr-{number}", "main", result, patch, number, tested_head=head)
            if pr["merged"]:
                finish_closed_companion(number)
        else:
            suite_pr = None
            api(f"repos/{BARN}/issues/{number}/comments", "-X", "POST", "-f", f"body={result['evidence']}")
        if not pr["merged"]:
            may_queue = outcome != "toast-disagrees" and queue_repair(args, pr, suite_pr)
            if may_queue == SENT_BACK:
                # Keep the codex-conformance request: the stage reruns on the follow-up head.
                return False
            label(number, "needs-decision", not may_queue)
        return True
    if stage in {"repair", "investigation"} and outcome == "patch":
        branch = f"codex/issue-{number}" if stage == "repair" else f"alarm/issue-{number}"
        pr = open_pr(BARN, branch, "master", result, patch, number, expected=head)
        if stage == "repair":
            label(pr, "codex-conformance", True)
        return True
    if outcome not in {"completed", "not-planned", "duplicate", "unresolved"}:
        raise ValueError(f"Unexpected outcome {outcome} for {stage}")
    api(f"repos/{BARN}/issues/{number}/comments", "-X", "POST", "-f", f"body={result['evidence']}")
    if outcome in {"completed", "not-planned"} and stage != "conformance":
        reason = "completed" if outcome == "completed" else "not_planned"
        api(f"repos/{BARN}/issues/{number}", "-X", "PATCH", "-f", "state=closed", "-f", f"state_reason={reason}")
    elif outcome == "duplicate" and stage == "repair":
        # repair.md: a cause shared with a named issue or PR. The evidence
        # just posted states it, so the fuzz reporter stops commenting.
        label(number, "fuzz-explained", True)
    else:
        label(number, "repair-needs-attention", True)
    return True


def cycle(args):
    for stage in STAGES:
        requested_label = f"codex-{stage}"
        queue = list(pages(api, f"repos/{BARN}/issues?state=all&labels={requested_label}&sort=created&direction=asc"))
        for item in queue:
            number = item["number"]
            if args.number and number != args.number:
                continue
            if stage != "conformance" and item["state"] != "open":
                label(number, requested_label, False)
                continue
            if not authorized_item(api, stage, item):
                print(f"Skipping unauthorized {stage} request #{number}: issue or PR opener", flush=True)
                continue
            actor = current_label_actor(api, number, {requested_label})
            if not (bot(actor, ACTIONS_BOT, WORKER_BOT) or writer(api, actor)):
                print(f"Skipping unauthorized {stage} request #{number}: label actor", flush=True)
                continue
            try:
                done = process(args, stage, item)
                if done:
                    label(number, f"codex-{stage}", False)
            finally:
                label(number, "codex-running", False)
            return done
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--number", type=int, help="Only take this queued issue or PR")
    parser.add_argument("--interval", type=int, help="Poll indefinitely at this interval in seconds")
    parser.add_argument("--user", default="barn-codex")
    parser.add_argument("--codex", default="/usr/local/libexec/barn-codex/codex")
    parser.add_argument("--publisher", type=Path, default=Path("/etc/barn-repair/github-app.json"))
    parser.add_argument("--initialize-labels", action="store_true")
    args = parser.parse_args()
    args.root = Path(__file__).resolve().parents[1]
    args.retry_at = 0
    if os.geteuid() != 0:
        parser.error("Run as the trusted publisher account (root), with Codex in --user")
    global PUBLISHER_TOKEN
    if not args.publisher.is_file():
        parser.error(f"Missing GitHub App publisher configuration at {args.publisher}")
    PUBLISHER_TOKEN = PublisherToken(json.loads(args.publisher.read_text(encoding="utf-8")))
    if args.initialize_labels:
        labels = {
            "codex-repair": "Queued for a Barn patch from Codex",
            "codex-conformance": "Queued for managed conformance from Codex",
            "codex-investigation": "Queued for an alarm investigation from Codex",
            "codex-running": "The Codex worker is taking this item",
            "codex-unavailable": "Codex reported a provider error for this item",
            "claude-unavailable": "Claude reported a provider error for this item",
            "repair-needs-attention": "The repair needs a maintainer decision",
            "fuzz-explained": ("Fuzz finding whose cause is stated on the issue; "
                               "the fuzz reporter stops commenting on its signature"),
        }
        existing = api(f"repos/{BARN}/labels?per_page=100")
        names = {item["name"] for item in existing}
        for name, description in labels.items():
            if name not in names:
                api(f"repos/{BARN}/labels", "-X", "POST", "-f", f"name={name}",
                    "-f", f"description={description}", "-f", "color=17575b")
        return 0
    while True:
        try:
            ok = cycle(args)
        except (subprocess.SubprocessError, ValueError, URLError) as error:
            print(f"Repair worker could not complete its stage: {failure_message(error)}", flush=True)
            ok = False
        if not args.interval:
            return int(not ok)
        time.sleep(max(args.interval, args.retry_at - time.time(), 0 if ok else 900))
        args.retry_at = 0


if __name__ == "__main__":
    raise SystemExit(main())
