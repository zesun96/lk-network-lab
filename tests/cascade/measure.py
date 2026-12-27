"""Drive synthetic calls and reduce live SDK, kernel and collector measurements."""

import json
import os
from pathlib import Path
import time

from stack import api, request, run, COLLECTOR, ROOT, ROOM


def millis():
    return time.time_ns() // 1_000_000


def load_totals(sample, key):
    return sum(r[key] for r in sample["Routes"].values())


def ownership(replica):
    data = json.loads(request(api(replica, f"/v1/rooms/{ROOM}/relays")))
    return {r["origin_region"]: r["owner_instance_id"] for r in data["relays"]}


def observer(stack, since, until, rooms):
    raw = request(f"{COLLECTOR}/api/report?from={since}&to={until}", token=stack.admin)
    data = json.loads(raw, object_hook=lambda row: {k.lower(): v for k, v in row.items()})
    index = {v: k for k, v in rooms.items()}
    columns = ("peers", "samples", "up", "down", "nacks", "rtx", "pli", "lost")
    found = {index[r["room"]]: {k: r[k] for k in columns} for r in data["rooms"]
             if r["room"] in index and r["origin"] == "sfu"}
    return {"partial": data["partial"], "matched": found}


def merge_reports(windows, regions):
    # The collector's rotating journal stores 120,000 rows. Query disjoint
    # half-open windows while the call is live. A SID may appear in each
    # window, so keep the largest participant count instead of adding them.
    totals = {}
    partial = False
    for window in windows:
        partial |= window["partial"] or set(window["matched"]) != set(regions)
        for name, row in window["matched"].items():
            group = totals.setdefault(name, {})
            for k, val in row.items():
                if k == "peers":
                    group[k] = max(group.get(k, 0), val)
                else:
                    group[k] = group.get(k, 0) + val
    return {"windows": len(windows), "matched": totals, "partial": partial}


def link_bytes(stack):
    if "relay" not in stack.namespaces:
        return (0, 0)
    data = json.loads(run("ip", "-s", "-j", "link", "show", "dev", "to-relay"))[0]
    # Bridge-side rx means a packet sent by the relay.
    return tuple(data["stats64"][side]["bytes"] for side in ("rx", "tx"))


class Resources:
    def __init__(self, stack):
        self.stack = stack
        self.low = float("inf")
        self.last = {}
        self.peak = {}

    def collect(self):
        free = int(Path("/proc/meminfo").read_text().split("MemAvailable:")[1].split()[0]) // 1024
        self.low = min(self.low, free)
        if free < 1024:
            raise RuntimeError("stopping: less than 1 GiB available on the node")
        now = time.monotonic()
        sfu_rss = sfu_cores = 0.0
        for name, proc in self.stack.workers.items():
            if name.startswith("ns-") or proc.poll() is not None:
                continue
            stat = Path(f"/proc/{proc.pid}/stat").read_text().rsplit(")", 1)[1].split()
            cpu = (int(stat[11]) + int(stat[12])) / os.sysconf("SC_CLK_TCK")
            mib = int(stat[21]) * os.sysconf("SC_PAGE_SIZE") / 2**20
            if name.startswith('sfu-'):
                sfu_rss += mib
            row = self.peak.setdefault(name, {"rssMiB": 0, "cores": 0})
            row["rssMiB"] = max(row["rssMiB"], round(mib, 1))
            if name in self.last:
                at, total = self.last[name]
                if now - at < .4:
                    continue
                cores = (cpu-total)/(now-at)
                if name.startswith('sfu-'):
                    sfu_cores += cores
                row["cores"] = max(row["cores"], round(cores, 2))
            self.last[name] = now, cpu
        total = self.peak.setdefault("allSFUs", {"rssMiB": 0, "cores": 0})
        total["rssMiB"] = max(total["rssMiB"], round(sfu_rss, 1))
        total["cores"] = max(total["cores"], round(sfu_cores, 2))


def fresh(sample):
    routes = sample["Routes"].values()
    return bool(routes) and all(r["Expected"] == r["Recent"] == r["Verified"] for r in routes)


def summary(samples):
    first, last = samples[0], samples[-1]
    delta = last["At"] - first["At"]
    labels = list(last["Routes"])
    def throughput(a, b):
        return (load_totals(b, "Bytes") - load_totals(a, "Bytes")) * .008 / (b["At"] - a["At"])
    return {
        "durationMs": delta,
        "minUsers": min(s["Active"] for s in samples),
        "minRecent": min(load_totals(s, "Recent") for s in samples),
        "minVerified": min(load_totals(s, "Verified") for s in samples),
        "maxGapMs": max(r["Gap"] for s in samples[1:] for r in s["Routes"].values()),
        "maxAgeMs": max(r["Age"] for s in samples for r in s["Routes"].values()),
        "meanMbps": round(throughput(first, last), 3),
        "peakMbps": round(max(throughput(a, b) for a, b in zip(samples, samples[1:])), 3),
        "packets": load_totals(last, "Packets") - load_totals(first, "Packets"),
        "markers": load_totals(last, "Markers") - load_totals(first, "Markers"),
        "changedEdges": load_totals(last, "ChangedEdges"),
        "overlapEdges": load_totals(last, "OverlapEdges"),
        "maxExtraPublications": max(sum(r["ExtraTracks"] for r in (s["Servers"] or {}).values())
                                    for s in samples),
        "directions": {k: last["Routes"][k]["Recent"] for k in labels},
    }


def video(stack, case):
    regions = len(stack.regions)
    profile = case.split("-")[0].removesuffix("300")
    large_fault = case.endswith("300")
    peers, pubs, subs = (12, 6, 5) if not large_fault and profile in ("smoke", "network", "failover") else (300, 17, 16)
    target = peers * subs
    rate = 12
    since = millis()
    if regions > 1:
        for r in stack.regions:
            request(api(0, f"/v1/rooms/{ROOM}/regions/{r}/activate"), "POST")
    stack.decoders = None
    taps = []
    if peers == 12 or large_fault:
        from decoder import Decoders, decode_ok
        stack.decoders = Decoders(stack)
        taps = ["-decode"]
    resources = Resources(stack)
    resources.collect()
    proc = stack.spawn("clients", "cascade-check", "-ivf", str(ROOT / "qa.ivf"),
                       "-regions", str(regions), "-peers", str(peers),
                       "-publishers", str(pubs), "-subscriptions", str(subs), "-rate", str(rate), *taps,
                       env=stack.env, stream=True)

    windows = []
    cursor = since

    def read():
        nonlocal cursor
        line = proc.stdout.readline()
        if not line:
            raise RuntimeError(f"probe exited with status {proc.wait(timeout=5)}")
        sample = json.loads(line)
        resources.collect()
        # Leave at least five seconds for the SFU export queue to drain.
        if large_fault and sample["At"] - cursor >= 50_000:
            windows.append(observer(stack, cursor, cursor + 45_000, sample["Rooms"]))
            cursor += 45_000
        return sample

    def window(seconds):
        samples = [read()]
        begin = link_bytes(stack)
        while samples[-1]["At"] - samples[0]["At"] < int(seconds*1000)-10:
            samples.append(read())
        end = link_bytes(stack)
        phase = summary(samples)
        phase["relayMbps"] = {k: round((b-a)*.008/phase["durationMs"], 3)
                              for k, a, b in zip(("out", "in"), begin, end)}
        return phase, samples

    report = {"plan": {"regions": regions, "users": peers, "publishers": pubs,
                       "subscriptions": subs, "joinsPerSecond": rate, "target": target}}
    consecutive = 0
    while True:
        s = read()
        ready = (s["Active"] == peers and s["Sending"] == pubs and s["Receivers"] == peers
                 and load_totals(s, "Expected") == target and fresh(s))
        consecutive = consecutive+1 if ready else 0
        if consecutive >= 3 or s["At"]-since > 35000 + peers*1000/rate or s["Failed"]:
            break
    report["ready"] = consecutive >= 3
    report["warmupMs"] = s["At"] - since
    report["joinP95Ms"], report["firstP95Ms"] = s["JoinP95"], s["FirstP95"]
    hold = 40 if peers == 300 and not large_fault and report["ready"] else 8
    steady, samples = window(hold)
    report["steady"] = steady
    if regions > 1:
        report["owners"] = ownership(0)
    last = samples[-1]
    servers = last["Servers"] or {}
    report["sfu"] = {r: {k: v for k, v in row.items() if k != "At"} for r, row in servers.items()}
    passed = (report["ready"] and steady["minUsers"] == peers and steady["minRecent"] == target
              and steady["minVerified"] == target and steady["maxExtraPublications"] == 0
              and len(servers) == regions and all(last["At"]-r["At"] < 4000 for r in servers.values())
              and all(r["Users"] == peers // regions for r in servers.values())
              and sum(r["RelaySubscribers"] for r in servers.values()) == (regions if regions > 1 else 0)
              and sum(r["RelayPublishers"] for r in servers.values()) == (regions-1)*pubs
              and sum(r["Publishers"] for r in servers.values()) == pubs
              and sum(r["RelayTracks"] for r in servers.values()) == (regions-1)*pubs
              and all(r["Other"] == 0 for r in servers.values()))
    if stack.decoders:
        report["decoded"] = stack.decoders.report(samples[0]["At"], last["At"])
        passed &= decode_ok(report["decoded"])
    if profile in ("network", "failover") and passed:
        from faults import exercise
        last, passed = exercise(profile, stack, report, window, read)

    windows.append(observer(stack, cursor, millis()+1, last["Rooms"]))
    report["observer"] = merge_reports(windows, stack.regions)
    report["peak"] = {k: v for k, v in resources.peak.items() if not k.startswith("decode-")}
    report["minAvailableMiB"] = resources.low
    report["final"] = {k: last[k] for k in ("Joined", "Active", "Sending", "Receivers",
                        "Reconnects", "Invalid", "Failed", "SubscribeErrors")}
    for name in ("OverlapEdges", "Flushes", "LateFlushes", "LateFlushEdges"):
        report["final"][name[0].lower() + name[1:]] = load_totals(last, name)
    report["final"]["verified"] = load_totals(last, "Verified")
    report["final"]["recent"] = load_totals(last, "Recent")
    proc.stdin.close()
    report["clientExit"] = proc.wait(timeout=20)
    seen = report["observer"]["matched"]
    report["passed"] = (passed and not report["observer"]["partial"] and len(seen) == regions
                        and all(seen[k]["peers"] >= r["Users"] + r["RelayPublishers"] + r["RelaySubscribers"]
                                for k, r in servers.items())
                        and all(r["samples"] > 0 and r["down"] > 0 for r in seen.values())
                        and report["clientExit"] == 0 and fresh(last)
                        and last["Active"] == peers and load_totals(last, "OverlapEdges") == 0
                        and not any(last[k] for k in ("Failed", "Invalid", "SubscribeErrors", "Reconnects")))
    return report
