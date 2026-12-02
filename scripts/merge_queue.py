"""Show and repair the state of the master merge queue.

status: each queue entry; the head entry's merge_group jobs with the runner
each one holds or how long it has waited; what every barn-merge runner is
running; superseded runs still queued; and the problems among those.

cancel-superseded: cancel queued runs that can no longer matter. A master push
run is superseded by a newer queued run of the same workflow; a pull_request
run by a newer commit on its pull request, or by the pull request closing. Only
queued runs are cancelled; a running job is never killed.
"""

import argparse
from datetime import datetime, timezone
import json
import subprocess
import sys


REPO = "MongooseMoo/barn"
MERGE_LABEL = "barn-merge"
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


def problems(entries, head_jobs, merge_runners, stale, now, grace=60):
    """Conditions that keep the queue from merging as fast as it can."""
    found = []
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


def collect(repo, branch):
    owner, name = repo.split("/")
    data = gh("api", "graphql", "-f", f"query={QUEUE_QUERY}", "-F", f"owner={owner}",
              "-F", f"name={name}", "-F", f"branch={branch}")
    entries = data["data"]["repository"]["mergeQueue"]["entries"]["nodes"]
    runners = paged(f"orgs/{owner}/actions/runners", "runners")
    merge_runners = [runner for runner in runners
                     if MERGE_LABEL in {label["name"] for label in runner["labels"]}]
    by_runner = {}
    # GitHub reports a run as queued while some of its jobs already run, so both lists are read.
    active = [run for state in ("in_progress", "queued")
              for run in paged(f"repos/{repo}/actions/runs?status={state}", "workflow_runs")]
    for run in active:
        for job in paged(f"repos/{repo}/actions/runs/{run['id']}/jobs?filter=latest", "jobs"):
            if job["status"] == "in_progress" and job.get("runner_name"):
                by_runner[job["runner_name"]] = {
                    "event": run["event"], "workflow": run["name"],
                    "branch": run["head_branch"], "job": job["name"], "started_at": job["started_at"]}
    for runner in merge_runners:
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
    return entries, head, head_jobs, merge_runners, superseded(queued, open_heads)


def status(repo, branch):
    now = datetime.now(timezone.utc)
    entries, head, head_jobs, merge_runners, stale = collect(repo, branch)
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
    found = problems(entries, head_jobs, merge_runners, stale, now)
    print("\nProblems:" if found else "\nNo problems.")
    for line in found:
        print(f"  - {line}")
    return 1 if found else 0


def cancel_superseded(repo, branch):
    _, _, _, _, stale = collect(repo, branch)
    failed = 0
    for run in stale:
        result = subprocess.run(("gh", "api", "-X", "POST", f"repos/{repo}/actions/runs/{run['id']}/cancel",
                                 "--silent"), text=True, capture_output=True)
        outcome = "cancelled" if result.returncode == 0 else f"failed: {result.stderr.strip()}"
        failed += result.returncode != 0
        print(f"{run['id']} {run['event']} {run['name']} on {run['head_branch']}: {outcome}")
    print(f"{len(stale) - failed} of {len(stale)} superseded queued run(s) cancelled")
    return 1 if failed else 0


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
