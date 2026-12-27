"""Print a compact Markdown comparison of saved cascade reports."""

import argparse
import json
from pathlib import Path


def table(headers, rows):
    print("| " + " | ".join(headers) + " |")
    print("| " + " | ".join(["---"] * len(headers)) + " |")
    for row in rows:
        print("| " + " | ".join("-" if v is None else str(v) for v in row) + " |")
    print()


def render(entries):
    video, network, recovery = [], [], []
    for name, data in entries:
        verdict = "PASS" if data["passed"] else "FAIL"
        if data["case"] == "audio":
            n = sum(status == "PASS" for status in data["tests"].values())
            print(f"Audio integration {n}/11 ({verdict})\n")
            continue
        call, steady, obs = data["plan"], data["steady"], data["observer"]
        video.append([name, verdict, call["users"], call["regions"],
                      f'{steady["minRecent"]}/{call["target"]}', data["joinP95Ms"],
                      data["firstP95Ms"], steady["meanMbps"], steady["relayMbps"]["out"],
                      sum(r["peers"] for r in obs["matched"].values()), obs["partial"]])
        for p in data.get("profiles", []):
            pixels = p["decodedAffected"]
            weak = p["groups"]["affected"]
            network.append([name, p["delayMs"], p["lossPct"], p.get("rttMs"),
                            f'{weak["minRecent"]}/{weak["expected"]}', weak["maxGapMs"],
                            f'{pixels["matching"]}/{pixels["frames"]}', pixels["maxGapMs"]])
        if "recovery" in data:
            r = data["recovery"]
            decoded = data["decodedRecovery"]
            times = [v["matchingByMs"] for k, v in decoded.items()
                     if len(set(k.split(">"))) == 2 and ("cut" not in data or "usw" in k)]
            latest = max(times) if times and None not in times else None
            recovery.append([name, data.get("takeover", {}).get("allOwnedByMs"),
                             r["allReceivingByMs"], latest, r["maxExtraPublications"],
                             r["overlapEdges"], data["final"]["lateFlushes"], r["stableMinRecent"]])
    if video:
        table(["Case", "Verdict", "Users", "Regions", "Steady RTP", "Join p95 ms",
               "First RTP p95 ms", "Payload Mbps", "Relay out Mbps", "Observed SIDs",
               "Partial"], video)
    if network:
        table(["Case", "Delay ms", "Loss %", "RTT ms", "Affected RTP", "RTP gap ms",
               "Matching / decoded", "Frame gap ms"], network)
    if recovery:
        table(["Case", "Owned ms", "All RTP ms", "Matching frame ms", "Extra tracks",
               "Interleaved edges", "Late flushes", "Stable RTP"], recovery)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="directory of run.sh JSON outputs")
    files = sorted(parser.parse_args().directory.glob("*.json"))
    if not files:
        parser.error("no reports found")
    results = []
    for file in files:
        try:
            report = json.loads(file.read_text(encoding="utf-8-sig"))
            if not isinstance(report, dict) or "case" not in report or "passed" not in report:
                parser.error(f"{file.name} is not a cascade test result")
        except (OSError, ValueError) as error:
            parser.error(f"{file.name}: {error}")
        results.append((file.stem, report))
    render(results)
