"""Split the managed conformance run into shards by YAML file, and check the split.

select  Print the moo-conformance arguments for one shard, one per line: a
        `_tests/<file>` selector for each YAML file in the shard, and for every
        shard but the first a `-k` expression that leaves out the suite's other
        test modules (test_task_cpu_seconds.py), which path selectors do not
        filter. The capability admission test runs in every shard, as AGENTS.md
        requires of any focused selection.
merge   Write one JUnit report holding every shard's testsuites.
check   Compare the shards' JUnit testcases with the full selection's
        collect-only output: every collected test in exactly one shard, the
        admission test in every shard, nothing a shard ran that was not
        collected. A shard rule can then never drop a test silently.
check-execution
        Require the default and supplemental Barn reports together to cover
        the runnable packaged cases.

Files are dealt to shards in path order, one unit at a time. A unit is a set of
files joined by a capability name (`provides`/`assumes`): the suite's capability
manager is per session, and a consumer whose provider is in another shard is
skipped as "has no provider", which --fail-on-unexpected-skip accepts.
The server quota suite runs in its own managed session because the pinned
harness does not run its teardown before moving to the next suite.
"""

import argparse
from collections import defaultdict
from pathlib import Path
import sys
import xml.etree.ElementTree as ET

ADMISSION = "test_capability_admission"
CONFORMANCE_MODULE = "test_conformance"
SERVER_QUOTA_SUITE = "server/limits.yaml"


def capability_names(doc):
    """Every capability a suite document provides or assumes, at suite or test level."""
    names = set()
    if not isinstance(doc, dict):
        return names
    for part in [doc] + [test for test in doc.get("tests") or [] if isinstance(test, dict)]:
        for key in ("provides", "assumes"):
            value = part.get(key)
            if isinstance(value, str):
                names.add(value)
            elif isinstance(value, list):
                names.update(str(name) for name in value)
    return names


def units(docs):
    """Files grouped by shared capability names, each group sorted, groups in path order."""
    parent = {path: path for path in docs}

    def root(path):
        while parent[path] != path:
            parent[path] = parent[parent[path]]
            path = parent[path]
        return path

    owner = {}
    for path in sorted(docs):
        for name in sorted(capability_names(docs[path])):
            if name in owner:
                a, b = root(owner[name]), root(path)
                parent[max(a, b)] = min(a, b)
            else:
                owner[name] = path
    groups = defaultdict(list)
    for path in sorted(docs):
        groups[root(path)].append(path)
    return sorted(groups.values())


def shard_files(docs, shard, count):
    """The files of shard (1-based) of count.

    Each top-level directory's units are dealt in path order starting from the
    first shard, so every directory, the slow server/ and audit/ included, is
    spread evenly over the shards.
    """
    if not 1 <= shard <= count:
        raise ValueError(f"shard {shard} is not between 1 and {count}")
    if SERVER_QUOTA_SUITE in docs:
        if count < 2:
            raise ValueError("the server quota suite needs its own shard")
        if shard == count:
            return [SERVER_QUOTA_SUITE]
        docs = {path: doc for path, doc in docs.items() if path != SERVER_QUOTA_SUITE}
        count -= 1
    dealt = defaultdict(int)
    files = []
    for unit in units(docs):
        directory = unit[0].split("/")[0]
        if dealt[directory] % count == shard - 1:
            files += unit
        dealt[directory] += 1
    return files


def select_args(files, shard, other_modules):
    if not files:
        raise ValueError(f"shard {shard} has no YAML files; without a selector it would run the whole suite")
    args = [f"_tests/{path}" for path in files]
    if shard > 1 and other_modules:
        args += ["-k", " and ".join(f"not {module}" for module in other_modules)]
    return args


def load_docs(tests_dir):
    import yaml  # the suite's environment provides PyYAML

    docs = {}
    for path in sorted(Path(tests_dir).rglob("*.yaml")):
        with open(path, encoding="utf-8") as f:
            docs[path.relative_to(tests_dir).as_posix()] = yaml.safe_load(f)
    return docs


def other_test_modules(package_dir):
    return sorted(path.stem for path in Path(package_dir).glob("test_*.py") if path.stem != CONFORMANCE_MODULE)


def collected_ids(text):
    """(classname, name) for each node ID printed by `--collect-only -q`, as pytest's JUnit names them."""
    ids = []
    for line in text.splitlines():
        module, sep, name = line.strip().partition("::")
        if sep and module.endswith(".py"):
            ids.append((module[:-3].replace("/", "."), name))
    return ids


def junit_ids(path):
    return [(case.get("classname", ""), case.get("name", "")) for case in ET.parse(path).getroot().iter("testcase")]


def check(collected, shards):
    """Problems with the shards' testcases against the collection, and a one-line count summary."""
    problems = []
    if not shards:
        return ["no shard reports"], ""
    where = defaultdict(list)
    for shard, ids in sorted(shards.items()):
        if not any(name == ADMISSION for _, name in ids):
            problems.append(f"shard {shard} did not run the capability admission test")
        for test in ids:
            if test[1] != ADMISSION:
                where[test].append(shard)
    expected = {test for test in collected if test[1] != ADMISSION}
    for test in sorted(expected - where.keys()):
        problems.append(f"collected but in no shard: {test}")
    for test in sorted(where.keys() - expected):
        problems.append(f"in a shard but not collected: {test}")
    for test, found in sorted(where.items()):
        if len(found) > 1:
            problems.append(f"in shards {', '.join(found)}: {test}")
    ran = sum(len(ids) for ids in shards.values())
    repeated = len(shards) - 1
    summary = (f"{ran} shard testcases = {len(collected)} collected + {repeated} repeated admission"
               if ran == len(collected) + repeated else
               f"{ran} shard testcases != {len(collected)} collected + {repeated} repeated admission")
    if ran != len(collected) + repeated and not problems:
        problems.append(summary)
    return problems, summary


def merge(paths):
    merged = ET.Element("testsuites")
    for path in paths:
        root = ET.parse(path).getroot()
        merged.extend(root.findall("testsuite") if root.tag == "testsuites" else [root])
    return merged


def check_execution(default_report, supplemental_report, tests_dir=None):
    from moo_conformance.conditions import parse_skip_conditions
    from moo_conformance.execution_ledger import (
        CaseOutcome,
        ExecutionLedgerError,
        enforce_execution_surface,
        parse_junit_report,
    )
    from moo_conformance.plugin import conformance_case_id, discover_yaml_tests, get_tests_dir

    if tests_dir is None:
        tests_dir = get_tests_dir()
    tests_dir = Path(tests_dir).resolve()
    cases = {
        conformance_case_id(path, test, tests_dir): test
        for path, _suite, test in discover_yaml_tests(test_dir=tests_dir)
    }
    outcomes = parse_junit_report(default_report)
    for case_id, result in parse_junit_report(supplemental_report).items():
        if case_id not in outcomes or case_id not in cases:
            raise ExecutionLedgerError(f"supplemental report has an unexpected case: {case_id}")
        if result.status in {"failed", "error"} or (
            result.status == "passed" and outcomes[case_id].status == "skipped"
        ):
            outcomes[case_id] = result

    # Barn runs on 64-bit profiles. Require the managed report to show that
    # the runner took the actual architecture condition declared by this case.
    arch_exclusions = set()
    for case_id, test in cases.items():
        outcome = outcomes.get(case_id)
        if outcome is None or outcome.status != "skipped" or test.skip_if is None:
            continue
        for condition in parse_skip_conditions(test.skip_if):
            if (
                condition.target == "feature"
                and condition.name == "64bit"
                and condition.skip_when_present
                and outcome == CaseOutcome("skipped", condition.skip_reason)
            ):
                arch_exclusions.add(case_id)
                break
    for case_id in arch_exclusions:
        del outcomes[case_id]

    ledger = enforce_execution_surface({"Barn profile union": outcomes}, cases.keys() - arch_exclusions)
    return ledger["executed_cases"], len(arch_exclusions)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    select = commands.add_parser("select", help="print one shard's moo-conformance arguments")
    select.add_argument("--suite", required=True, help="moo-conformance-tests checkout")
    select.add_argument("--shard", required=True, type=int)
    select.add_argument("--of", required=True, type=int, dest="count")
    merge_cmd = commands.add_parser("merge", help="merge shard JUnit reports")
    merge_cmd.add_argument("--out", required=True)
    merge_cmd.add_argument("reports", nargs="+")
    check_cmd = commands.add_parser("check", help="check shard reports against a collect-only listing")
    check_cmd.add_argument("--collected", required=True, help="output of moo-conformance --collect-only -q")
    check_cmd.add_argument("reports", nargs="+", metavar="SHARD=JUNIT")
    execution_cmd = commands.add_parser("check-execution", help="check execution across Barn profiles")
    execution_cmd.add_argument("--default", required=True, type=Path)
    execution_cmd.add_argument("--supplemental", required=True, type=Path)
    args = parser.parse_args(argv)

    if args.command == "select":
        package = Path(args.suite) / "src" / "moo_conformance"
        files = shard_files(load_docs(package / "_tests"), args.shard, args.count)
        print("\n".join(select_args(files, args.shard, other_test_modules(package))))
        return 0
    if args.command == "merge":
        ET.ElementTree(merge(args.reports)).write(args.out, encoding="utf-8", xml_declaration=True)
        return 0
    if args.command == "check-execution":
        from moo_conformance.execution_ledger import ExecutionLedgerError

        try:
            executed, excluded = check_execution(args.default, args.supplemental)
        except ExecutionLedgerError as exc:
            execution_cmd.exit(1, f"{exc}\n")
        print(f"Barn profiles executed {executed} cases; {excluded} require a 32-bit build")
        return 0
    shards = {}
    for report in args.reports:
        shard, sep, path = report.partition("=")
        if not sep:
            parser.error(f"report {report} is not SHARD=JUNIT")
        shards[shard] = junit_ids(path)
    problems, summary = check(collected_ids(Path(args.collected).read_text(encoding="utf-8")), shards)
    print(summary)
    for problem in problems:
        print(problem, file=sys.stderr)
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
