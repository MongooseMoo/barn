"""Exercise the world comparison on small exports."""

import json
from pathlib import Path
import tempfile
import unittest

from compare_world_exports import compare


def waif(number, owner="#2", value="1"):
    return {"class": "#9", "id": number, "owner": owner, "propdefs_length": 1,
            "properties": [[0, "p", {"value": value}]], "type": "waif_def"}


def room(name, **values):
    return {"id": name, "properties": [[key, {"value": value}] for key, value in values.items()], "type": "object"}


def ref(number):
    return f'["waif_ref" -> {number}]'


def key(number):
    return f'"[\\"waif_ref\\" -> {number}]"'


# Object #1 keys a map by two waifs of equal content; #2 holds the first.
WORLD = [room("#1", m=f"[{key(1)} -> {ref(1)}, {key(2)} -> {ref(2)}]"), waif(1), waif(2), room("#2", w=ref(1))]


class WorldExportTests(unittest.TestCase):
    def run_compare(self, first, second, **options):
        with tempfile.TemporaryDirectory() as directory:
            paths = []
            for name, records in (("a", first), ("b", second)):
                path = Path(directory) / name
                path.write_bytes(b"".join(json.dumps(r, separators=(",", ":"), sort_keys=True).encode() + b"\n"
                                          for r in records))
                paths.append(path)
            result = compare(*paths, **options)
            return sum(result["different"].values()), result["renumbered"]

    def test_same_world(self):
        self.assertEqual(self.run_compare(WORLD, WORLD), (0, 0))

    def test_equal_waif_keys_numbered_another_way(self):
        # The whole pairing is 1 and 2 exchanged: #2 and #3 show both halves.
        first = WORLD + [room("#3", w=ref(2))]
        second = WORLD[:3] + [room("#2", w=ref(2)), room("#3", w=ref(1))]
        self.assertEqual(self.run_compare(first, second), (0, 2))

    def test_both_holders_on_one_waif(self):
        # #2 and #3 hold two waifs in one world and the same waif in the other.
        first = WORLD + [room("#3", w=ref(2))]
        second = WORLD[:3] + [room("#2", w=ref(1)), room("#3", w=ref(1))]
        self.assertNotEqual(self.run_compare(first, second)[0], 0)

    def test_exchanged_waifs_of_other_content(self):
        first = [WORLD[0], waif(1), waif(2, value="5"), room("#2", w=ref(1)), room("#3", w=ref(2))]
        second = [WORLD[0], waif(1), waif(2, value="5"), room("#2", w=ref(2)), room("#3", w=ref(1))]
        self.assertNotEqual(self.run_compare(first, second)[0], 0)

    def test_renumbering_follows_what_a_waif_holds(self):
        # Waif 1 holds 3 and waif 2 holds 4, of other content: exchanging 1
        # and 2 alone is no renumbering, exchanging 3 and 4 too is one.
        def world(third, fourth, holders):
            return [WORLD[0], waif(1, value=ref(3)), waif(2, value=ref(4)), waif(3, value=third),
                    waif(4, value=fourth), *(room(f"#{n}", w=ref(w)) for n, w in zip((2, 3), holders))]
        self.assertEqual(self.run_compare(world("7", "7", (1, 2)), world("7", "7", (2, 1))), (0, 4))
        self.assertEqual(self.run_compare(world("7", "8", (1, 2)), world("8", "7", (2, 1))), (0, 4))
        self.assertNotEqual(self.run_compare(world("7", "8", (1, 2)), world("7", "8", (2, 1)))[0], 0)

    def test_world_only_stops_where_the_tasks_begin(self):
        # A waif only a task holds is defined after the first task.
        tasks = [{"id": 7, "stack": ref(3), "type": "task"}, waif(3), {"id": 8, "stack": "{}", "type": "task"}]
        self.assertEqual(self.run_compare(WORLD + tasks, WORLD), (3, 0))
        self.assertEqual(self.run_compare(WORLD + tasks, WORLD, world_only=True), (0, 0))
        self.assertEqual(self.run_compare(WORLD, WORLD[:-1] + tasks, world_only=True), (1, 0))

    def test_changed_value_and_missing_record(self):
        changed = WORLD[:2] + [waif(2, owner="#3")] + WORLD[3:]
        self.assertEqual(self.run_compare(WORLD, changed), (1, 0))
        self.assertEqual(self.run_compare(WORLD, WORLD[:-1]), (1, 0))


if __name__ == "__main__":
    unittest.main()
