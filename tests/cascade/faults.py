"""Affect only the relay <-> usw path or the first disposable relay process."""

import json
import re
import signal
import subprocess

from decoder import decode_ok
from stack import RELAY_IP, run, sfu_ip
from measure import fresh, millis, ownership

# Each qdisc is on a bridge egress port, inside the private test network.
PORTS = {"to-usw": RELAY_IP, "to-relay": sfu_ip(1)}


def shape(delay, loss):
    for port, source in PORTS.items():
        run("tc", "qdisc", "add", "dev", port, "root", "handle", "1:", "prio", "bands", "3",
            "priomap", *(["0"]*16))
        args = ["delay", f"{delay}ms"] if delay else ["loss", "random", f"{loss}%"]
        run("tc", "qdisc", "add", "dev", port, "parent", "1:3", "handle", "30:", "netem",
            "limit", "4096", *args)
        run("tc", "filter", "add", "dev", port, "parent", "1:", "protocol", "ip",
            "prio", "1", "u32", "match", "ip", "src", source + "/32", "flowid", "1:3")


def counters():
    stats = {}
    for port in PORTS:
        rows = json.loads(run("tc", "-s", "-j", "qdisc", "show", "dev", port))
        q = next(row for row in rows if row["handle"] == "30:")
        stats[port] = {k: q[k] for k in ("packets", "drops")}
    return stats


def clear():
    for port in PORTS:
        run("tc", "qdisc", "del", "dev", port, "root")


def probe(stack):
    return subprocess.Popen([*stack.namespaces["relay"], "ping", "-q", "-n", "-i", ".25",
                             "-c", "3", "-W", "1", sfu_ip(1)], text=True,
                            env={"LC_ALL": "C", "PATH": "/usr/bin:/bin"},
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)


def group(route, crash):
    src, dst = route.split(">")
    if src == dst:
        return "local"
    if crash or "usw" in (src, dst):
        return "affected"
    return "other"


def breakdown(samples, crash=False, include_first=False):
    rows = {}
    for category in ("local", "other", "affected"):
        paths = [p for p in samples[0]["Routes"] if group(p, crash) == category]
        if not paths:
            continue
        data = [[s["Routes"][p] for p in paths] for s in samples]
        rows[category] = {
            "expected": sum(r["Expected"] for r in data[0]),
            "minRecent": min(sum(r["Recent"] for r in row) for row in data),
            "maxGapMs": max(r["Gap"] for row in data[0 if include_first else 1:] for r in row),
            "maxAgeMs": max(r["Age"] for row in data for r in row),
            "markers": sum(b["Markers"] - a["Markers"] for a, b in zip(data[0], data[-1])),
        }
    return rows


def controls_ok(groups):
    return all(row["minRecent"] == row["expected"] for k, row in groups.items() if k != "affected")


def weak_network(stack, window, target):
    rows = []
    for delay, loss in [(30, 0), (80, 0), (150, 0), (0, 1), (0, 3), (0, 5), (0, 10)]:
        shape(delay, loss)
        try:
            ping = probe(stack) if delay else None
            window(2)
            phase, samples = window(15)
            stats = counters()
        finally:
            clear()
        groups = breakdown(samples)
        entry = {"delayMs": delay, "lossPct": loss, "tc": stats, "groups": groups,
                 "durationMs": phase["durationMs"], "meanMbps": phase["meanMbps"]}
        passed = controls_ok(groups) and all(r["packets"] > 0 for r in stats.values())
        pixels = stack.decoders.report(samples[0]["At"], samples[-1]["At"])
        affected = [v for k, v in pixels.items() if group(k, False) == "affected"]
        entry["decodedAffected"] = {
            "frames": sum(r["frames"] for r in affected),
            "matching": sum(r["matching"] for r in affected),
            "maxGapMs": max(r["maxGapMs"] for r in affected),
        }
        passed &= all(r["matching"] > 0 for r in affected)
        if ping:
            out, _ = ping.communicate(timeout=5)
            match = re.search(r"= [\d.]+/([\d.]+)/", out)
            avg = float(match[1]) if match else None
            entry["rttMs"] = avg
            passed &= avg is not None and abs(avg - 2*delay) < 15
        else:
            passed &= all(r["drops"] > 0 for r in stats.values())
        _, normal = window(4)
        entry["passed"] = passed and fresh(normal[-1]) and phase["minRecent"] == target
        rows.append(entry)
    return rows


def exercise(case, stack, report, window, read):
    crash = case == "failover"
    target = report["plan"]["target"]
    passed = True
    if crash:
        stack.relay(1)
        phase, before = window(8)
        report["standby"] = {"owners": ownership(1), "minRecent": phase["minRecent"],
                             "extra": phase["maxExtraPublications"]}
        passed = (report["standby"]["owners"] == {r: "relay-0" for r in stack.regions}
                  and fresh(before[-1]) and phase["minRecent"] == target
                  and phase["maxExtraPublications"] == 0)
        started = millis()
        proc = stack.workers["relay-0"]
        proc.kill()
        passed &= proc.wait(timeout=3) == -signal.SIGKILL
    else:
        report["profiles"] = weak_network(stack, window, target)
        passed = all(r["passed"] for r in report["profiles"])
        shape(0, 100)
        try:
            interrupted = millis()
            _, blocked = window(5.5)
            report["cut"] = {"tc": counters(), "groups": breakdown(blocked)}
        finally:
            clear()
        started = millis()
        cut = report["cut"]
        cut["durationMs"] = started - interrupted
        passed &= (controls_ok(cut["groups"]) and cut["groups"]["affected"]["minRecent"] == 0
                   and all(r["drops"] > 0 and r["packets"] == 0 for r in cut["tc"].values()))

    samples = []
    restored = owner_at = None
    owners = {}
    while True:
        s = read()
        elapsed = s["At"] - started
        if elapsed < 0:
            continue
        samples.append(s)
        switched = all(row["ChangedEdges"] == row["Expected"] for k, row in s["Routes"].items()
                       if group(k, True) == "affected")
        if (restored is None and (not crash or switched) and fresh(s)
                and all(r["Age"] <= elapsed for r in s["Routes"].values())):
            restored = elapsed
        if crash and owner_at is None:
            owners = ownership(1)
            if owners == {r: "relay-1" for r in stack.regions}:
                owner_at = elapsed
        if elapsed >= 45_000 or (restored is not None and elapsed >= restored + 10_000
                                 and (not crash or owner_at is not None)):
            break
    phase, after = window(8)
    # The first sample may already include the interval spanning the outage.
    groups = breakdown(samples + after, crash, include_first=True)
    report["recovery"] = {
        "allReceivingByMs": restored, "groups": groups,
        "maxExtraPublications": max(sum(r["ExtraTracks"] for r in (s["Servers"] or {}).values())
                                    for s in samples + after),
        "changedEdges": phase["changedEdges"], "overlapEdges": phase["overlapEdges"],
        "stableMinRecent": phase["minRecent"],
        "stableMaxExtra": phase["maxExtraPublications"],
    }
    paused = {}
    if crash:
        for point in samples:
            for path, row in point["Routes"].items():
                if row["Recent"] == 0:
                    paused.setdefault(path, point["At"])
    decoded = stack.decoders.report(started, after[-1]["At"], recovery=True, resume_after=paused)
    report["decodedRecovery"] = decoded
    if not crash:
        during = stack.decoders.report(interrupted + 500, started)
        cut["decodedFrames"] = {k: v["frames"] for k, v in during.items()}
        passed &= all(v["frames"] == 0 for k, v in during.items() if group(k, False) == "affected")
    stable = stack.decoders.report(after[0]["At"], after[-1]["At"])
    report["recovery"]["stableMinMatchingFrames"] = min(r["matching"] for r in stable.values())
    passed &= decode_ok(stable)
    if crash:
        report["takeover"] = {"allOwnedByMs": owner_at, "owners": owners}
        passed &= owner_at is not None and phase["changedEdges"] == groups["affected"]["expected"]
        # Preserve a strict publication-level verdict even if all the RTP
        # interleaving is explained by the old SFU downtracks being flushed.
        observed = {}
        for point in samples + after:
            servers = point["Servers"] or {}
            if len(servers) != len(stack.regions):
                continue
            timestamp = max(v["At"] for v in servers.values())
            if timestamp >= started:
                observed[timestamp-started] = sum(v["ExtraTracks"] for v in servers.values())
        extra = [at for at, count in observed.items() if count > 0]
        report["publicationOverlap"] = {
            "firstSeenMs": min(extra, default=None),
            "lastSeenMs": max(extra, default=None),
            "clearByMs": next((at for at, count in sorted(observed.items())
                               if extra and at > max(extra) and not count), None),
            "duplicateFree": not extra,
        }
        passed &= not extra
    passed &= (restored is not None and controls_ok(groups) and phase["minRecent"] == target
               and phase["maxExtraPublications"] == 0 and phase["minUsers"] == report["plan"]["users"])
    return after[-1], passed
