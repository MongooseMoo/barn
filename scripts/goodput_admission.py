"""Resolve master only when there is no pending or active merge work."""

import argparse
import re
import subprocess
import sys
import time

from conformance_suite_alarm import api


UNFINISHED = ("requested", "waiting", "pending", "queued", "in_progress")
QUERY = """
query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { name target { oid } }
    mergeQueue(branch: "master") { entries(first: 1) { totalCount } }
  }
}
"""


def count(value):
    if type(value) is not int or value < 0:
        raise ValueError("invalid GitHub count")
    return value


def master_state(repo):
    owner, name = repo.split("/", 1)
    response = api("graphql", post={"query": QUERY, "variables": {"owner": owner, "name": name}})
    if response.get("errors"):
        raise ValueError("merge queue GraphQL query returned errors")
    repository = response["data"]["repository"]
    master = repository["defaultBranchRef"]
    sha = master["target"]["oid"]
    if master["name"] != "master" or not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise ValueError("missing valid default master commit")
    return sha, count(repository["mergeQueue"]["entries"]["totalCount"])


def admit(repo, expected=None):
    sha, queued = master_state(repo)
    if queued or (expected and sha != expected):
        return None
    for status in UNFINISHED:
        path = f"repos/{repo}/actions/runs?event=merge_group&status={status}&per_page=1"
        if count(api(path)["total_count"]):
            return None
    return sha if master_state(repo) == (sha, 0) else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--expected", help="require this exact master SHA")
    parser.add_argument("--wait-minutes", type=int, default=0)
    parser.add_argument("--load-limit", type=float)
    args = parser.parse_args()
    if args.wait_minutes and args.load_limit is not None:
        parser.error("host load is checked only in one-shot mode")
    deadline = time.monotonic() + 60 * args.wait_minutes
    while True:
        try:
            if args.load_limit is not None:
                with open("/proc/loadavg", encoding="ascii") as proc:
                    load = float(proc.read().split()[0])
                if not load < args.load_limit:
                    print(f"Host load {load} reached {args.load_limit}; deferring.", file=sys.stderr)
                    return
            sha = admit(args.repo, args.expected)
        except (KeyError, TypeError, ValueError, IndexError, AttributeError,
                OSError, subprocess.CalledProcessError) as error:
            raise SystemExit(f"Goodput admission could not verify idle state: {error}") from error
        if sha:
            print(sha)
            return
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            print("Merge work is present or master advanced; deferring.", file=sys.stderr)
            return
        time.sleep(min(30, remaining))


if __name__ == "__main__":
    main()
