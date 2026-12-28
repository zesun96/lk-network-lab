"""Opt-in validation of the two isolated PVE endpoints through the lab API.

Run on the controller host only. Publishes the initial two-port design if
requested and applies one temporary downlink outage to the synthetic phone A.
"""

import argparse
import json
import os
import time
import urllib.error
import urllib.request


def wait(probe, seconds=15):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        result = probe()
        if result:
            return result
        time.sleep(.3)
    raise RuntimeError("Timed out waiting for " + probe.__name__)


def verify(port, publish, switch_only=False, extended=False):
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    base = f"http://127.0.0.1:{port}/pve/api/"

    def api(path, body=None):
        req = urllib.request.Request(base + path, data=json.dumps(body).encode() if body is not None else None,
                                     headers={"Content-Type": "application/json", "X-Lab": "1"})
        try:
            with client.open(req, timeout=12) as res:
                return json.load(res)
        except urllib.error.HTTPError as ex:
            raise RuntimeError(f"{path} returned HTTP {ex.code}: {ex.read(220)!r}") from None

    def status():
        return api("physical/status")

    first_seen = status()["agent"]["lastSeen"]

    def connected():
        s = status()
        return (s["agent"]["online"] and s["agent"]["lastSeen"] > first_seen
                and all(p["fresh"] for p in s["virtual"]["peers"]))

    wait(connected, 25)
    s, view = status(), api("physical/network")
    if s["active"] or s["virtual"].get("call") or s["virtual"]["starting"] or s["publishing"]:
        raise RuntimeError("Workspace busy")
    assert s["managed"] and s["agent"]["enabled"]
    assert [(p["id"], p["subnet"], p["vlan"], p["up"]) for p in s["agent"]["ports"]] == [
        ("a", "10.61.10.0/24", 110, True), ("b", "10.61.20.0/24", 120, True)]
    assert {x["id"] for x in view["network"]["devices"]} == {
        "gateway", "switch", "ap-1", "ap-2", "sfu", "phone-a", "phone-b"}
    assert not view["problems"], view["problems"]
    if not view["current"]:
        if not publish or view["revision"] != 1:
            raise RuntimeError("Publish the validated virtual design first")
        item = api("physical/network/publish", dict(revision=1, confirm=True, fingerprint=view["fingerprint"]))
        wait(lambda: status()["policyReady"])
        receipt = api("physical/network")["deployments"][0]
        assert item["id"] == receipt["id"] and receipt["state"] == "applied"
    print("PASS both virtual peers and the managed gateway are online", flush=True)

    def media():
        st = status()["virtual"]
        if st.get("call") != live["call"]:
            raise RuntimeError("The test SFU ended before the media baseline was ready")
        return st if all(x["fresh"] and x["joined"] and x["gapMs"] < 1000 and x["received"] > 80
                         for x in st["peers"]) else None

    live = api("physical/call", {"start": True})
    active = None
    try:
        initial = wait(media, 35)
        print("PASS two-way synthetic LiveKit RTP", [p["received"] for p in initial["peers"]], flush=True)
        if switch_only or extended:
            duration = 10500 if extended else 3500
            move = {"revision": view["revision"], "from": "a", "to": "b", "durationMs": duration}
            preview = api("physical/switch/preview", move)
            assert not preview.get("blocked")
            expected = dict(device="switch", port="P1", oldVlan=110, newVlan=120)
            assert all(preview["move"].get(k) == v for k, v in expected.items())
            move.update(live=True, confirm=True, fingerprint=preview["fingerprint"])
            active = api("physical/switch/run", move)["id"]
            wait(lambda: (status()["active"] or {}).get("state") == "running")
            wait(lambda: not status()["active"], 48 if extended else 28)
            report = api("physical/runs/" + active)
            active = None
            assert report["state"] == "completed" and len(report["confirmedMs"]) == 1
            restored = report["recovery"]["after"]["peers"][0]
            recovery = report["recovery"]
            print("REPORT", report["id"], "checked after ms", recovery["checkedAt"] - recovery["removedAt"],
                  "media restored", recovery["confirmed"], flush=True)
            assert recovery["confirmed"] and restored["longestMs"] > duration - 1000
            if extended:
                assert restored["missedPolls"] > 0 and restored["reconnects"] > 0
                assert restored["received"] > initial["peers"][0]["received"]
                print("PASS retained cumulative counters after a missed lease", restored["missedPolls"],
                      "missed polls", restored["reconnects"], "reconnects", flush=True)
            online = [s["virtual"]["peers"] for s in report["samples"] if s.get("virtual")]
            assert any(b["seen"] - a["seen"] > 1400 for a, b in online), "no isolated A heartbeat gap"
            baseline = [p["received"] for p in status()["virtual"]["peers"]]

            def port_restored():
                peers = status()["virtual"]["peers"]
                return peers if all(p["online"] and p["joined"] and p["received"] > n + 30
                                    for p, n in zip(peers, baseline)) else None

            peers = wait(port_restored, 20)
            print("PASS P1 110 -> 120 -> 110", report["id"], "RTP gaps ms",
                  [p["longestMs"] for p in peers], "media restored on both phones", flush=True)
            return
        plan = api("catalog")["blank"]
        plan.update(name="PVE A · Opus recovery", durationMs=7000, timeline=[
            {"atMs": 0, "link": "wifi", "down": {"blocked": True}},
            {"atMs": 2600, "link": "wifi", "down": {}}])
        body = dict(plan=plan, link="wifi", target="a", client="10.61.10.20",
                    revision=view["revision"], direction="down", live=True,
                    joinId="pve-" + live["call"], expectedSubnet="10.61.10.0/24")
        body["fingerprint"] = api("physical/preview", body)["fingerprint"]
        active = api("physical/run", body)["id"]
        wait(lambda: not status()["active"], 22)
        report = api("physical/runs/" + active)
        active = None
        assert report["state"] == "completed" and len(report["confirmedMs"]) == 2
        assert report["down"]["drops"] > 0 and report["up"]["drops"] == 0
        assert report.get("controlStart") and any(s.get("control") for s in report["samples"])
        assert any(x["virtual"].get("call") == live["call"] for x in report["samples"])
        assert report["recovery"]["confirmed"] and report["recovery"]["checkedAt"] > report["recovery"]["removedAt"]
        assert report["virtualStart"]["call"] == live["call"]
        assert all(x.get("sid") for x in report["virtualStart"]["peers"]), "missing LiveKit peer mapping"
        rows = report.get("sfuRows", [])
        names = {x.get("peer") for x in rows}
        print("SFU rows during test", len(rows), "mapped endpoints", len({"virtual-a", "virtual-b"} & names), flush=True)
        assert {"virtual-a", "virtual-b"} <= names, "missing SFU samples for the two virtual phones"
        current = status()["virtual"]
        before = [x["received"] for x in current["peers"]]

        def recovered():
            st = status()["virtual"]
            return st if all(x["received"] > n + 20 for x, n in zip(st["peers"], before)) else None

        final = wait(recovered)
        a, b = final["peers"]
        print("REPORT", report["id"], "applied ms", report["confirmedMs"], "drops", report["down"]["drops"],
              "A/B max gap ms", a["longestMs"], b["longestMs"], "SFU rows", final["sfuRows"], flush=True)
        assert a["longestMs"] >= 1900 and b["longestMs"] < 650
        assert b["received"] - initial["peers"][1]["received"] > a["received"] - initial["peers"][0]["received"] + 55
        print("PASS isolated downlink loss and recovery", flush=True)
    finally:
        s = status()
        if active and (s["active"] or {}).get("id") == active:
            api("physical/stop", {"id": active})
        if s["virtual"].get("call") == live["call"]:
            api("physical/call", {"start": False, "id": live["call"]})
        wait(lambda: not status()["active"] and not status()["virtual"].get("call"))


if __name__ == "__main__":
    if not __debug__ or os.getenv("LK_PVE_TEST") != "1":
        raise SystemExit("Requires LK_PVE_TEST=1 and a dedicated PVE workspace")
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, default=18791)
    parser.add_argument("--publish-initial", action="store_true")
    parser.add_argument("--switch-only", action="store_true", help="Temporarily move P1 to VLAN 120 instead of applying media loss")
    parser.add_argument("--lease-loss", action="store_true", help="Move P1 for 10.5 s to exercise the peer lease")
    args = parser.parse_args()
    verify(args.port, args.publish_initial, args.switch_only, args.lease_loss)
