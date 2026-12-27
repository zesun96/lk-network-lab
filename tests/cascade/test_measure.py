"""Offline tests for the cascade harness. No privileges or network access."""

from contextlib import redirect_stdout
from io import StringIO
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from decoder import Decoders, decode_ok
from faults import breakdown, controls_ok, group
from measure import fresh, merge_reports, summary
from stack import Stack
from summarize import render


def sample(at, received, gap):
    def route(count, active, interval):
        return {"Expected": count, "Verified": count, "Recent": active,
                "Gap": interval, "Age": 100, "Packets": at, "Markers": at // 100,
                "Bytes": 100*at, "OverlapEdges": 0, "ChangedEdges": 0}
    paths = {"fra>fra": route(3, 3, 100), "syd>fra": route(2, 2, 100),
             "usw>syd": route(4, received, gap)}
    return {"At": at, "Active": 9, "Servers": {}, "Routes": paths}


class HarnessTest(unittest.TestCase):
    @patch("stack.run")
    @patch("stack.os.stat")
    def test_refuse_parent_and_existing_interfaces(self, stat, run):
        stack = Stack(3)
        with patch.dict("os.environ", {"PARENT_NETNS": "7"}):
            stat.return_value = SimpleNamespace(st_ino=7)
            with self.assertRaises(RuntimeError):
                stack.sandbox()
            run.assert_not_called()
            stat.return_value = SimpleNamespace(st_ino=8)
            run.return_value = '[{"ifname":"lo"},{"ifname":"eth0"}]'
            with self.assertRaises(RuntimeError):
                stack.sandbox()
            run.assert_called_once_with("ip", "-j", "link")

    def test_lease_profiles_are_explicit(self):
        for case, ttl in (("failover", "10s"), ("failover300", "10s"),
                          ("failover-fast", "4s"), ("failover-long", "25s")):
            self.assertEqual(Stack(3, case).timing["lease_ttl"], ttl)

    def test_failed_recovery_remains_visible(self):
        data = {
            "case": "failover", "passed": False,
            "plan": {"users": 12, "regions": 3, "target": 60},
            "steady": {"minRecent": 60, "meanMbps": 7.3, "relayMbps": {"out": 1.6}},
            "observer": {"matched": {"syd": {"peers": 9}}, "partial": False},
            "joinP95Ms": 10, "firstP95Ms": 250,
            "recovery": {"allReceivingByMs": None, "maxExtraPublications": 12,
                         "overlapEdges": 0, "stableMinRecent": 12},
            "decodedRecovery": {"syd>fra": {"matchingByMs": None}},
            "final": {"lateFlushes": 288},
        }
        output = StringIO()
        with redirect_stdout(output):
            render([("test", data)])
        self.assertIn("| test | FAIL |", output.getvalue())
        self.assertIn("| test | - | - | - | 12 | 0 | 288 | 12 |", output.getvalue())

    def test_windows_do_not_add_people_or_drop_partial_flag(self):
        def chunk(count, partial):
            return {"partial": partial, "matched": {"fra": {"peers": count, "samples": 12}}}
        report = merge_reports([chunk(100, True), chunk(109, False)], ["fra"])
        self.assertTrue(report["partial"])
        self.assertEqual(report["matched"]["fra"], {"peers": 109, "samples": 24})
        self.assertTrue(merge_reports([chunk(100, False)], ["fra", "syd"])["partial"])
        self.assertFalse(merge_reports([chunk(100, False)], ["fra"])["partial"])

    def test_missing_route_is_not_recovered(self):
        snapshot = sample(1, 0, 0)
        self.assertFalse(fresh(snapshot))
        snapshot = sample(2, 4, 0)
        self.assertTrue(fresh(snapshot))
        snapshot["Routes"]["usw>syd"]["Verified"] = 3
        self.assertFalse(fresh(snapshot))
        self.assertFalse(fresh({"Routes": {}}))

    def test_compare_controls_and_recovery(self):
        rows = [sample(500, 0, 0), sample(1000, 4, 6100), sample(1500, 4, 100)]
        self.assertTrue(controls_ok(breakdown(rows)))
        self.assertEqual(group("syd>fra", True), "affected")
        self.assertEqual(group("usw>usw", False), "local")
        self.assertEqual(breakdown(rows)["affected"]["minRecent"], 0)
        self.assertEqual(breakdown(rows[1:], include_first=True)["affected"]["maxGapMs"], 6100)
        self.assertEqual(breakdown(rows[1:])["affected"]["maxGapMs"], 100)
        self.assertEqual(summary(rows)["meanMbps"], 2.4)
        rows[0]["Routes"]["syd>fra"]["Recent"] = 0
        self.assertFalse(controls_ok(breakdown(rows)))

    def test_inflight_frame_is_not_recovery(self):
        d = Decoders.__new__(Decoders)
        d.frames = {"syd>syd": [(99, b"a")],
                    "syd>usw": [(80, b"a"), (100, b"a"), (13000, b"a")]}
        rows = d.report(100, 14000, True, {"syd>usw": 2800})
        self.assertEqual(rows["syd>usw"]["matchingByMs"], 12900)
        self.assertEqual(rows["syd>usw"]["matchingGapMs"], 12900)
        rows = d.report(100, 4000, True, {"syd>usw": 2800})
        self.assertIsNone(rows["syd>usw"]["matchingByMs"])

    def test_decoder_reference_and_gaps(self):
        d = Decoders.__new__(Decoders)
        d.frames = {"syd>syd": [(10, b"a"), (100, b"b")],
                    "syd>usw": [(20, b"a"), (80, b"x"), (120, b"b")]}
        r = d.report(50, 150, recovery=True)
        self.assertEqual(r["syd>usw"]["frames"], 2)
        self.assertEqual(r["syd>usw"]["matching"], 1)
        self.assertEqual(r["syd>usw"]["matchingByMs"], 70)
        self.assertEqual(r["syd>usw"]["matchingGapMs"], 100)
        self.assertIsNone(d.report(50, 90, True)["syd>usw"]["matchingByMs"])
        self.assertFalse(decode_ok(r))
        frozen = {k: {"frames": 80, "matching": 80, "distinct": 1} for k in range(9)}
        self.assertFalse(decode_ok(frozen))


if __name__ == "__main__":
    unittest.main()
