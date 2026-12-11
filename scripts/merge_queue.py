"""Show and repair the state of the master merge queue.

status: each queue entry; the head entry's merge_group jobs with the runner
each one holds or how long it has waited; what every barn-merge runner is
running; superseded runs still queued; and the problems among those.

cancel-superseded: request cancellation for queued runs that can no longer matter.
A master push run is superseded by a newer queued run of the same workflow; a
pull_request run by a newer commit on its pull request, or by the pull request
closing. Only runs reported as queued are selected. After normal cancellation,
known read-only summaries can be force-cancelled if they are the only queued jobs.
"""

import argparse
from datetime import datetime, timezone
import json
import subprocess
import sys
import time
from typing import Any


REPO = "MongooseMoo/barn"
MERGE_LABEL = "barn-merge"
CANCELLATION_TIMEOUT_SECONDS = 300
COMPLETED_CANCELLATION_CONFLICT = "Cannot cancel a workflow run that is completed. (HTTP 409)"
READ_ONLY_SUMMARIES = {
    ".github/workflows/ci.yml": {"Cross-engine checkpoint restart"},
    ".github/workflows/elle.yml": {"Serializable histories and negative control"},
    ".github/workflows/jepsen.yml": {
        "Checkpoint durability campaign", "Checkpoint stage schedule and negative controls",
    },
}
QUEUE_QUERY = """query($owner:String!,$name:String!,$branch:String!){
  repository(owner:$owner,name:$name){mergeQueue(branch:$branch){entries(first:100){nodes{
    position state enqueuedAt headCommit{oid} pullRequest{number title}}}}}}"""


def gh(*args):
    output = subprocess.run(("gh", *args), text=True, check=True, capture_output=True).stdout
    return json.loads(output) if output.strip() else {}


def paged(path, key):
    items = []
    page = 1
    while True:
        batch = gh("api", f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}")[key]
        items += batch
        if len(batch) < 100:
            return items
        page += 1


def age(stamp, now):
    if not stamp:
        return "-"
    # GitHub's clock can run slightly ahead of this machine's.
    seconds = max(0, int((now - datetime.fromisoformat(stamp.replace("Z", "+00:00"))).total_seconds()))
    return f"{seconds // 60}m{seconds % 60:02d}s"


def superseded(queued, open_heads):
    """Queued runs that can no longer matter.

    queued: queued workflow runs. open_heads: head branch -> head sha of every
    open pull request.
    """
    stale = []
    newest = {}
    for run in queued:
        if run["event"] == "push":
            key = (run["name"], run["head_branch"])
            if key not in newest or run["created_at"] > newest[key]["created_at"]:
                newest[key] = run
    for run in queued:
        if run["event"] == "push":
            if newest[(run["name"], run["head_branch"])] is not run:
                stale.append(run)
        elif run["event"] == "pull_request":
            if open_heads.get(run["head_branch"]) != run["head_sha"]:
                stale.append(run)
    return stale


def problems(entries, head_jobs, merge_runners, stale, now, job_pools=(), grace=60):
    """Conditions that keep the queue from merging as fast as it can."""
    found = []
    for pool in job_pools:
        if pool["queued"] and not pool["hosted"] and not pool["online"]:
            found.append(f"{pool['queued']} job(s) need labels {pool['labels']} that no online runner carries")
    waiting = [job for job in head_jobs if job["status"] == "queued"
               and (now - datetime.fromisoformat(job["created_at"].replace("Z", "+00:00"))).total_seconds() > grace]
    if waiting:
        held = [runner for runner in merge_runners if runner["busy"] and runner.get("job")
                and runner["job"]["event"] != "merge_group"]
        idle = [runner for runner in merge_runners if runner["status"] == "online" and not runner["busy"]]
        detail = []
        if held:
            detail.append("held by other work: " + ", ".join(runner["name"] for runner in held))
        if idle:
            detail.append("idle: " + ", ".join(runner["name"] for runner in idle))
        found.append(f"queue head has {len(waiting)} job(s) waiting for a runner"
                     + (f" ({'; '.join(detail)})" if detail else ""))
    offline = [runner["name"] for runner in merge_runners if runner["status"] != "online"]
    if offline:
        found.append("offline barn-merge runners: " + ", ".join(offline))
    if entries and entries[0]["state"] == "UNMERGEABLE":
        found.append(f"queue head #{entries[0]['pullRequest']['number']} is UNMERGEABLE")
    if stale:
        found.append(f"{len(stale)} superseded run(s) still queued (run cancel-superseded)")
    return found


COMMON_LABELS = {"self-hosted", "linux", "x64"}


def pools(runners, jobs):
    """Group unfinished jobs by the labels they ask for, with the runners able to take them.

    runners: org runners as the API lists them. jobs: unfinished jobs, each with
    the "event" and "workflow" of its run added. A runner can take a job when it
    carries every label the job asks for (GitHub compares labels ignoring case).
    """
    grouped = {}
    for job in jobs:
        key = tuple(sorted(label.lower() for label in job["labels"]))
        grouped.setdefault(key, []).append(job)
    result = []
    for key, members in grouped.items():
        able = [runner for runner in runners
                if set(key) <= {label["name"].lower() for label in runner["labels"]}]
        queued = [job for job in members if job["status"] == "queued"]
        kinds = {}
        for job in queued:
            kind = f"{job['event']} {job['workflow']}"
            kinds[kind] = kinds.get(kind, 0) + 1
        result.append({
            "labels": ",".join(label for label in key if label not in COMMON_LABELS) or ",".join(key),
            "hosted": not any(label in COMMON_LABELS for label in key),
            "online": sum(runner["status"] == "online" for runner in able),
            "busy": sum(runner["status"] == "online" and runner["busy"] for runner in able),
            "runners": len(able),
            "running": len(members) - len(queued),
            "queued": len(queued),
            "oldest": min((job["created_at"] for job in queued), default=None),
            "kinds": kinds,
        })
    return sorted(result, key=lambda pool: (-pool["queued"], pool["labels"]))


def collect(repo, branch) -> dict[str, Any]:
    owner, name = repo.split("/")
    data = gh("api", "graphql", "-f", f"query={QUEUE_QUERY}", "-F", f"owner={owner}",
              "-F", f"name={name}", "-F", f"branch={branch}")
    entries = data["data"]["repository"]["mergeQueue"]["entries"]["nodes"]
    runners = paged(f"orgs/{owner}/actions/runners", "runners")
    merge_runners = [runner for runner in runners
                     if MERGE_LABEL in {label["name"] for label in runner["labels"]}]
    by_runner = {}
    jobs = []
    # GitHub reports a run as queued while some of its jobs already run, so both lists are read.
    active = [run for state in ("in_progress", "queued")
              for run in paged(f"repos/{repo}/actions/runs?status={state}", "workflow_runs")]
    for run in active:
        for job in paged(f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=latest", "jobs"):
            if job["status"] not in ("queued", "in_progress"):
                continue
            job["event"], job["workflow"] = run["event"], run["name"]
            jobs.append(job)
            if job["status"] == "in_progress" and job.get("runner_name"):
                by_runner[job["runner_name"]] = {
                    "event": run["event"], "workflow": run["name"],
                    "branch": run["head_branch"], "job": job["name"], "started_at": job["started_at"]}
    for runner in runners:
        runner["job"] = by_runner.get(runner["name"])
    head_jobs = []
    head = next((entry for entry in entries if entry["headCommit"]), None)
    if head:
        sha = head["headCommit"]["oid"]
        runs = gh("api", f"repos/{repo}/actions/runs?event=merge_group&head_sha={sha}&per_page=100")
        for run in runs["workflow_runs"]:
            for job in paged(f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=latest", "jobs"):
                job["workflow"] = run["name"]
                head_jobs.append(job)
    queued = [run for run in active if run["status"] == "queued"]
    pulls = gh("pr", "list", "--repo", repo, "--state", "open", "--limit", "1000",
               "--json", "headRefName,headRefOid")
    open_heads = {pull["headRefName"]: pull["headRefOid"] for pull in pulls}
    return {"entries": entries, "head": head, "head_jobs": head_jobs, "runners": runners,
            "merge_runners": merge_runners, "jobs": jobs, "stale": superseded(queued, open_heads)}


def status(repo, branch):
    now = datetime.now(timezone.utc)
    state = collect(repo, branch)
    entries, head, head_jobs = state["entries"], state["head"], state["head_jobs"]
    merge_runners, stale = state["merge_runners"], state["stale"]
    job_pools = pools(state["runners"], state["jobs"])
    print(f"Merge queue ({repo} {branch}): {len(entries)} entr{'y' if len(entries) == 1 else 'ies'}")
    for entry in entries:
        print(f"  {entry['position']}. #{entry['pullRequest']['number']} {entry['state']}"
              f" queued {age(entry['enqueuedAt'], now)} ago  {entry['pullRequest']['title']}")
    if head:
        print(f"\nHead #{head['pullRequest']['number']} merge-group jobs:")
        for job in sorted(head_jobs, key=lambda job: (job["status"] != "queued", job["workflow"], job["name"])):
            if job["status"] == "queued":
                where = f"WAITING {age(job['created_at'], now)} for {','.join(job['labels'])}"
            elif job["status"] == "in_progress":
                where = f"running {age(job['started_at'], now)} on {job['runner_name']}"
            else:
                where = f"{job['conclusion']} on {job.get('runner_name') or '-'}"
            print(f"  {job['workflow']} / {job['name']}: {where}")
    print("\nJobs by the runner labels they need:")
    for pool in job_pools:
        runners = ("GitHub-hosted" if pool["hosted"] else
                   f"{pool['online']}/{pool['runners']} runners online, {pool['busy']} busy")
        waited = f", oldest waiting {age(pool['oldest'], now)}" if pool["oldest"] else ""
        print(f"  {pool['labels']}: {pool['running']} running, {pool['queued']} queued{waited} ({runners})")
        for kind, count in sorted(pool["kinds"].items(), key=lambda item: -item[1]):
            print(f"      {count} queued: {kind}")
    print(f"\n{MERGE_LABEL} runners:")
    for runner in sorted(merge_runners, key=lambda runner: runner["name"]):
        job = runner["job"]
        if runner["status"] != "online":
            what = "OFFLINE"
        elif not runner["busy"]:
            what = "idle"
        elif job:
            mark = "" if job["event"] == "merge_group" else "  <- not queue work"
            what = (f"{job['event']} {job['workflow']} / {job['job']} on {job['branch']}"
                    f" for {age(job['started_at'], now)}{mark}")
        else:
            # The runner list and the job lists are read at different moments,
            # or the job belongs to another repository.
            what = "busy (no running job of this repository listed for it)"
        print(f"  {runner['name']}: {what}")
    if stale:
        print("\nSuperseded queued runs:")
        for run in stale:
            print(f"  {run['id']} {run['event']} {run['name']} on {run['head_branch']}")
    found = problems(entries, head_jobs, merge_runners, stale, now, job_pools)
    print("\nProblems:" if found else "\nNo problems.")
    for line in found:
        print(f"  - {line}")
    return 1 if found else 0


def request_cancellation(path, endpoint):
    result = subprocess.run(("gh", "api", "-X", "POST", f"{path}/{endpoint}", "--silent"),
                            text=True, capture_output=True)
    return None if result.returncode == 0 else result.stderr.strip() or "GitHub request failed"


def orphaned_summaries(run, jobs):
    allowed = READ_ONLY_SUMMARIES.get(run.get("path"), ())
    outstanding = [job for job in jobs if job["status"] != "completed"]
    return (run["status"] == "queued" and bool(outstanding)
            and any(job.get("conclusion") == "cancelled" for job in jobs)
            and all(job["status"] == "queued" and job["name"] in allowed
                    for job in outstanding))


def cancel_superseded(repo, branch):
    stale = collect(repo, branch)["stale"]
    accepted = {}
    already_completed = 0
    failed = False
    for run in stale:
        path = f"repos/{repo}/actions/runs/{run['id']}"
        error = request_cancellation(path, "cancel")
        label = f"{run['id']} {run['event']} {run['name']} on {run['head_branch']}"
        if error is not None and error.endswith(COMPLETED_CANCELLATION_CONFLICT):
            try:
                current = gh("api", path)
            except (subprocess.CalledProcessError, json.JSONDecodeError) as exc:
                error += f"; run status check failed: {(getattr(exc, 'stderr', None) or str(exc)).strip()}"
            else:
                status = current.get("status") if isinstance(current, dict) else None
                attempt = current.get("run_attempt") if isinstance(current, dict) else None
                if status == "completed" and (run.get("run_attempt") is None or attempt == run["run_attempt"]):
                    already_completed += 1
                    terminal = current.get("conclusion")
                    print(f"{label}: already completed" + (f"/{terminal}" if terminal else ""))
                    continue
                error += f"; run status check returned {status or 'unknown'} (attempt {attempt or 'unknown'})"
        if error is None:
            accepted[run["id"]] = run
        failed |= error is not None
        outcome = "cancellation request accepted" if error is None else f"failed: {error}"
        print(f"{label}: {outcome}")
    print(f"GitHub accepted cancellation requests for {len(accepted)} of {len(stale)} superseded queued runs")
    if already_completed:
        print(f"GitHub confirmed {already_completed} superseded run(s) already completed")

    candidates = {run_id: run for run_id, run in accepted.items()
                  if repo == REPO and run.get("path") in READ_ONLY_SUMMARIES
                  and run.get("run_attempt") is not None}
    if not candidates:
        return int(failed)

    print("Waiting for the normal five-minute cancellation window before checking summaries", flush=True)
    time.sleep(CANCELLATION_TIMEOUT_SECONDS)
    still_stale = {run["id"]: run for run in collect(repo, branch)["stale"]}
    for run_id, original in candidates.items():
        path = f"repos/{repo}/actions/runs/{run_id}"
        current = gh("api", path)
        if current["run_attempt"] != original["run_attempt"]:
            continue
        if current["status"] == "completed":
            print(f"{run_id}: completed/{current['conclusion']}")
            continue
        if run_id not in still_stale:
            continue
        jobs = paged(f"{path}/attempts/{current['run_attempt']}/jobs", "jobs")
        if not orphaned_summaries(current, jobs):
            continue
        error = request_cancellation(path, "force-cancel")
        failed |= error is not None
        outcome = "force-cancellation request accepted" if error is None else f"force-cancellation failed: {error}"
        print(f"{run_id}: {outcome}")
    return int(failed)


def main(argv=None):
    parser = argparse.ArgumentParser(description=(__doc__ or "").split("\n\n")[0])
    parser.add_argument("command", choices=("status", "cancel-superseded"), nargs="?", default="status")
    parser.add_argument("--repo", default=REPO)
    parser.add_argument("--branch", default="master")
    args = parser.parse_args(argv)
    if args.command == "status":
        return status(args.repo, args.branch)
    return cancel_superseded(args.repo, args.branch)


if __name__ == "__main__":
    sys.exit(main())
