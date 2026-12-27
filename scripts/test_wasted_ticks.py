import unittest

import wasted_ticks


def census(seconds, ticks, retried, sole, shared, edges):
    return {
        "Work": {"Seconds": seconds, "VMTicks": ticks, "RetryTicks": retried},
        "Contention": {
            "Sole": {"Ticks": sole},
            "Shared": {"Ticks": shared},
            "Unattributed": {"Ticks": 0},
            "Edges": [
                {
                    "Kind": "property", "Reason": reason, "Object": obj, "Name": "queue", "Field": "",
                    "ReadSite": {"Obj": 7, "Verb": "run", "Line": 3}, "Involved": {"Ticks": n},
                }
                for obj, reason, n in edges
            ],
        },
    }


class WastedTicksTest(unittest.TestCase):
    before = census(10, 5_000_000, 1_000_000, 0, 1_000_000, [(1, "value-changed", 1_000_000)])

    def test_counts_only_the_window(self):
        after = census(20, 25_000_000, 9_000_000, 2_000_000, 7_000_000,
                       [(1, "value-changed", 5_000_000), (2, "value-changed", 3_000_000)])
        out = wasted_ticks.report(self.before, after)
        self.assertIn("Wasted: 40.0% of ticks, 0.80 million a second", out)
        self.assertIn("Useful: 1.20 million ticks a second", out)
        self.assertIn("Lost for one reason only: 25%", out)
        self.assertIn("Lost for several reasons at once: 75%", out)
        self.assertIn("property value-changed: 7.0 million, places: 1", out)

    def test_says_when_reasons_were_left_out(self):
        after = census(20, 25_000_000, 9_000_000, 2_000_000, 7_000_000, [])
        self.assertNotIn("INCOMPLETE", wasted_ticks.report(self.before, after))
        after["Contention"]["DroppedEdges"] = 12
        self.assertIn("INCOMPLETE: the census was full and left out 12 reasons", wasted_ticks.report(self.before, after))

    def test_refuses_captures_out_of_order(self):
        with self.assertRaises(SystemExit):
            wasted_ticks.report(self.before, self.before)


if __name__ == "__main__":
    unittest.main()
