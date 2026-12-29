"""Opt-in smoke and calibration tests for the private QA socket on Linux."""

import json
import os
import pathlib
import subprocess
import sys
import time

SOCKET = "/run/lkq-kernel.sock"
BINARY = "/opt/lkq-kernel/qa-kernel"


def run(loss, burst, tcp=False):
    plan = {
        "version": 1, "name": "QA release calibration",
        "durationMs": 6000 if tcp else 20000,
        "seed": 413,
        "peers": [
            {"id": "sender", "role": "publisher", "path": ["studio"]},
            {"id": "viewer", "role": "subscriber", "path": ["wifi"]},
        ],
        "links": [{"id": "studio"}, {"id": "wifi", "down": {
            "lossPct": loss, "burstPackets": burst,
        }}],
        "timeline": [],
    }
    request = {"scenario": plan, "approximate": True, "nat": True,
               "probeKbps": 0 if tcp else 4000, "tcp": tcp, "fallback": tcp}
    payload = subprocess.check_output([
        "curl", "--fail", "--silent", "--show-error", "--max-time", "120",
        "--unix-socket", SOCKET, "-H", "Content-Type: application/json",
        "--data-binary", "@-", "http://localhost/run",
    ], input=json.dumps(request).encode())
    result = json.loads(payload)
    if result.get("error") or not result.get("released") or result.get("stopped"):
        raise RuntimeError(result.get("error") or "incomplete trial")
    viewer = next(c for c in result["windows"][-1]["clients"] if c["id"] == "viewer")
    link = result["links"]["wifi/down"]
    total = link["packets"] + link["drops"]
    actual = 100 * link["drops"] / max(total, 1)
    print(json.dumps({
        "transport": "tcp" if tcp else "udp", "loss": loss, "burst": burst,
        "total": total, "drops": link["drops"], "measuredPct": round(actual, 3),
        "media": viewer["packets"], "probe": viewer.get("probePackets", 0),
        "probeHoles": viewer.get("probeHoles", 0), "released": result["released"],
        "fingerprint": result["fingerprint"],
    }), flush=True)
    if viewer["packets"] < 5 or not result["sfuSamples"]:
        raise RuntimeError("no verified end-to-end media")
    if not tcp:
        if total < 4000 or not viewer.get("probePackets"):
            raise RuntimeError("insufficient calibration traffic")
        if (not loss and link["drops"]) or (loss and abs(actual-loss) > max(1.5, loss * .35)):
            raise RuntimeError("unexpected drop distribution")
    if tcp and not any(result.get("udpAttempts", {}).values()):
        raise RuntimeError("fallback did not observe the initial UDP attempt")


if __name__ == "__main__":
    if os.getenv("LK_QA_KERNEL_RELEASE_TEST") != "1":
        sys.exit("Set LK_QA_KERNEL_RELEASE_TEST=1 on an idle QA host")
    if os.getuid() == 0 or pathlib.Path(SOCKET).stat().st_uid != os.getuid():
        sys.exit("Run as the QA socket owner")
    flags = json.loads(subprocess.check_output([BINARY, "-check-loss"]))
    if flags["args"][1] != "gemodel" or not flags["activeTCP"]:
        sys.exit("Rebuild with node scripts/build-kernel.mjs")
    for args in [(0, 0), (3, 2), (9, 4), (0, 0, True)]:
        run(*args)
        time.sleep(1)
