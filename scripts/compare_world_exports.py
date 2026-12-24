#!/usr/bin/env python3
"""Compare two exports of one world made by $porting_utils:export().

An export is one JSON record per line: every object, each followed by the
WAIFs and anonymous objects it is the first to hold, then every waiting task.
WAIFs and anonymous objects are numbered as the export first meets them, and
appear elsewhere as ["waif_ref" -> 12] or ["anon_ref" -> 3].

Two exports of the same world are the same byte for byte, but for one case: a
map with several WAIF or anonymous keys of equal content. A server orders
those by memory address, so they can be numbered either way round. Where two
records differ only in such numbers, this script pairs the numbers up, follows
the pairs through the definitions they name, and then holds every record that
mentions a renumbered value to the pairing. The worlds agree only if the
pairing is one to one and nothing else differs.

Exports of a live game hold players' data. By default only counts are printed;
--details also names records and fields, and is for private use.

Exit status: 0 the worlds agree, 1 they differ, 2 a file cannot be read.
"""

from __future__ import annotations

import argparse
import collections
import json
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from moo_literal import LiteralError, parse_literal  # noqa: E402

REF = re.compile(rb'(waif|anon)_ref(\\*)" -> (\d+)')
DEFINITION = re.compile(rb'"id":\d+,')
TASK = b'"type":"task"'
KINDS = {b'"type":"waif_def"': b"waif", b'"type":"anon_def"': b"anon"}


def refs(line: bytes) -> list[tuple[bytes, int]]:
    return [(m[1], int(m[3])) for m in REF.finditer(line)]


def defined(line: bytes) -> tuple[bytes, int] | None:
    """The value a definition record defines, or None for another record."""
    record = None
    for marker, kind in KINDS.items():
        if marker in line:
            record = json.loads(line)
            if record.get("type") == kind.decode() + "_def":
                return kind, record["id"]
    return None


def shape(line: bytes) -> bytes:
    """line without its reference numbers."""
    return REF.sub(rb'\1_ref\2" -> _', line)


def sorted_maps(value):
    """A parsed literal with each map's entries in one fixed order."""
    kind, body = value[0], value[1]
    if kind == "list":
        return (kind, tuple(sorted_maps(item) for item in body))
    if kind == "map":
        return (kind, tuple(sorted(((sorted_maps(k), sorted_maps(v)) for k, v in body), key=repr)))
    return value


def meaning(record):
    """A record with the maps inside its literals in one fixed order."""
    if isinstance(record, dict):
        return {key: meaning(value) for key, value in record.items() if key != "id" or isinstance(value, str)}
    if isinstance(record, list):
        return [meaning(value) for value in record]
    if isinstance(record, str) and "_ref" in record:
        try:
            return sorted_maps(parse_literal(record))
        except LiteralError:
            return record
    return record


def first_path(a, b, path: str = "") -> str:
    """Where two records first differ."""
    if type(a) is not type(b):
        return path + " (type)"
    if isinstance(a, dict):
        if a.keys() != b.keys():
            return path + " (keys)"
        for key in a:
            if a[key] != b[key]:
                return first_path(a[key], b[key], f"{path}.{key}")
    if isinstance(a, list):
        if len(a) != len(b):
            return path + " (length)"
        for x, y in zip(a, b):
            if x != y:
                return first_path(x, y, path + "[]")
    return path


class Export:
    """One export: where each line starts, and where each value is defined."""

    def __init__(self, path: Path):
        self.file = path.open("rb")
        self.definitions: dict[tuple[bytes, int], int] = {}

    def line_at(self, offset: int) -> bytes:
        self.file.seek(offset)
        return self.file.readline()


def compare(first: Path, second: Path, *, world_only: bool = False) -> dict:
    """Counts of the two exports' records and of those that differ. With
    world_only, each export ends where its waiting tasks begin: barn eval
    loads a world without its tasks. What only a task holds is met after the
    first task, so the records before it are the whole world."""
    a, b = Export(first), Export(second)
    result = {"records": [0, 0], "renumbered": 0, "different": collections.Counter(), "details": []}
    pairs: dict[tuple[bytes, int], tuple[bytes, int]] = {}
    work: list[tuple[tuple[bytes, int], tuple[bytes, int]]] = []
    differing: list[tuple[int, int]] = []

    def differ(line_a: bytes, line_b: bytes) -> None:
        x, y = json.loads(line_a), json.loads(line_b)
        path = first_path(x, y)
        result["different"][f"{x.get('type')} {path}"] += 1
        result["details"].append((x.get("type"), x.get("id"), y.get("id"), path))

    def pair_up(line_a: bytes, line_b: bytes) -> bool:
        """Pair the references of two records alike but for their numbers."""
        if shape(line_a) != shape(line_b):
            return False
        for x, y in zip(refs(line_a), refs(line_b)):
            if pairs.setdefault(x, y) != y:
                return False
            work.append((x, y))
        return True

    def record(file) -> bytes:
        line = file.readline()
        return b"" if world_only and TASK in line else line

    offset_a = offset_b = 0
    with first.open("rb") as file_a, second.open("rb") as file_b:
        while True:
            line_a, line_b = record(file_a), record(file_b)
            if not line_a or not line_b:
                break
            for export, line, offset in ((a, line_a, offset_a), (b, line_b, offset_b)):
                if (value := defined(line)) is not None:
                    export.definitions[value] = offset
            if line_a != line_b:
                differing.append((offset_a, offset_b))
            result["records"][0] += 1
            result["records"][1] += 1
            offset_a += len(line_a)
            offset_b += len(line_b)
        for index, line, rest in ((0, line_a, file_a), (1, line_b, file_b)):
            extra = 0
            while line:
                extra += 1
                line = record(rest)
            result["records"][index] += extra
            if extra:
                result["different"]["records only in one export"] += extra

    unlike = []
    for offsets in differing:
        line_a, line_b = a.line_at(offsets[0]), b.line_at(offsets[1])
        if not pair_up(line_a, line_b):
            unlike.append((line_a, line_b))
    # A renumbered value's own references are renumbered with it.
    followed = set()
    while work:
        x, y = work.pop()
        if x == y or (x, y) in followed:
            continue
        followed.add((x, y))
        if x in a.definitions and y in b.definitions:
            pair_up(without_id(a.line_at(a.definitions[x])), without_id(b.line_at(b.definitions[y])))
    moved = {x: y for x, y in pairs.items() if x != y}
    for line_a, line_b in unlike:
        # A renumbered value's definition is compared with its pair's below.
        if defined(line_a) not in moved:
            differ(line_a, line_b)
    result["renumbered"] = len(moved)
    if not moved:
        return finish(a, b, result)
    if set(moved) != set(moved.values()):
        result["different"]["renumbering is not one to one"] += 1
        return finish(a, b, result)

    def renamed(line: bytes) -> bytes:
        def number(m: re.Match) -> bytes:
            kind, n = moved.get((m[1], int(m[3])), (m[1], int(m[3])))
            return b'%s_ref%s" -> %d' % (kind, m[2], n)
        return REF.sub(number, line)

    # Hold every record that mentions a moved value, equal or not, to the pairing.
    a.file.seek(0)
    b.file.seek(0)
    reported = {(kind, x) for kind, x, _, _ in result["details"]}
    while (line_a := record(a.file)) and (line_b := record(b.file)):
        place = a.file.tell(), b.file.tell()
        value = defined(line_a)
        if value in moved:
            line_b = b.line_at(b.definitions[moved[value]])
        elif not any(ref in moved for ref in refs(line_a) + refs(line_b)):
            continue
        x, y = json.loads(renamed(line_a)), json.loads(line_b)
        if meaning(x) != meaning(y) and (x.get("type"), x.get("id")) not in reported:
            differ(without_id(renamed(line_a)), without_id(line_b))
        a.file.seek(place[0])
        b.file.seek(place[1])
    return finish(a, b, result)


def without_id(line: bytes) -> bytes:
    return DEFINITION.sub(b"", line, count=1)


def finish(a: Export, b: Export, result: dict) -> dict:
    a.file.close()
    b.file.close()
    return result


def main() -> int:
    parser = argparse.ArgumentParser(description="Compare two exports of one world made by $porting_utils:export().")
    parser.add_argument("first", type=Path)
    parser.add_argument("second", type=Path)
    parser.add_argument("--details", action="store_true", help="also name the records and fields that differ (private)")
    args = parser.parse_args()
    try:
        result = compare(args.first, args.second)
    except (OSError, json.JSONDecodeError, KeyError) as error:
        print(f"cannot compare: {type(error).__name__}", file=sys.stderr)
        return 2
    different = sum(result["different"].values())
    print(f"{result['records'][0]} and {result['records'][1]} records, {different} differences, "
          f"{result['renumbered']} equal values numbered another way")
    for what, count in result["different"].most_common():
        print(f"  {count} {what}")
    if args.details:
        for detail in result["details"][:50]:
            print("  ", *detail)
    return 1 if different else 0


if __name__ == "__main__":
    sys.exit(main())
