"""Say how many VM ticks a Barn server wasted between two conflict census captures, and by which patterns.

    python scripts/wasted_ticks.py before.json after.json

The captures are two reads of /debug/conflict-census from one server process,
taken with CONFLICT_CENSUS = 1. docs/reducing-wasted-ticks.md is the procedure.
"""

import argparse
import collections
import json


def edges(census):
    """Ticks involved per (kind, reason, resource, read site) of the contention edges."""
    found = collections.Counter()
    for edge in census["Contention"]["Edges"]:
        site = edge["ReadSite"]
        # The object is left out: the same line reading many objects is one place.
        resource = edge["Name"] or edge["Field"] or f"#{edge['Object']}"
        if edge["Kind"] == "task":
            resource = "a task"  # its name is the task's number, different every time
        where = f"#{site['Obj']}:{site['Verb']} line {site['Line']}"
        found[edge["Kind"], edge["Reason"].split(" ")[0], resource, where] += edge["Involved"]["Ticks"]
    return found


def report(before, after, places=5):
    def work(name):
        return after["Work"][name] - before["Work"][name]

    ticks, wasted, seconds = work("VMTicks"), work("RetryTicks"), work("Seconds")
    if ticks <= 0 or seconds <= 0:
        raise SystemExit("the second capture must be a later one from the same server process")
    lines = [
        f"Wasted: {100 * wasted / ticks:.1f}% of ticks, {wasted / seconds / 1e6:.2f} million a second",
        f"Useful: {(ticks - wasted) / seconds / 1e6:.2f} million ticks a second",
    ]

    def lost(name):
        return after["Contention"][name]["Ticks"] - before["Contention"][name]["Ticks"]

    total = max(1, lost("Sole") + lost("Shared") + lost("Unattributed"))
    lines.append(f"Lost for one reason only: {100 * lost('Sole') / total:.0f}% of wasted ticks")
    lines.append(f"Lost for several reasons at once: {100 * lost('Shared') / total:.0f}% of wasted ticks")

    dropped = after["Contention"].get("DroppedEdges", 0) - before["Contention"].get("DroppedEdges", 0)
    if dropped:
        lines.append(f"INCOMPLETE: the census was full and left out {dropped} reasons, so the places below are not all of them.")

    patterns = collections.defaultdict(collections.Counter)
    for (kind, reason, resource, where), n in (edges(after) - edges(before)).items():
        patterns[kind, reason][resource, where] += n
    lines.append("Patterns, by ticks involved. One lost task counts under each of its reasons, so do not add these up.")
    for (kind, reason), found in sorted(patterns.items(), key=lambda item: -item[1].total()):
        lines.append(f"{kind} {reason}: {found.total() / 1e6:.1f} million, places: {len(found)}")
        for (resource, where), n in found.most_common(places):
            lines.append(f"    {n / 1e6:.1f} million, {resource} read at {where}")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("before", type=argparse.FileType(encoding="utf-8"))
    parser.add_argument("after", type=argparse.FileType(encoding="utf-8"))
    parser.add_argument("-n", "--places", type=int, default=5, help="places to list per pattern (default 5)")
    args = parser.parse_args()
    print(report(json.load(args.before), json.load(args.after), args.places))


if __name__ == "__main__":
    main()
