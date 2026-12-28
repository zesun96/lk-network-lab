"""Opt-in integration test for two VLANs, the controller and a physical gateway.

Run only inside a fresh, disposable Linux network namespace. Use absolute paths
to the two trusted release binaries. No service, physical NIC or host route is
configured. Optional SFU and peer binaries add a synthetic two-way Opus call.
"""

import contextlib
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess as sp
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request


def namespace(pid):
    return os.readlink(f"/proc/{pid}/ns/net")


def isolated():
    if (os.getenv("LK_PHYSNET_TEST") != "1" or namespace("self") == namespace(1)
            or socket.if_nameindex() != [(1, "lo")]):
        raise SystemExit("Requires LK_PHYSNET_TEST=1 in an empty private network namespace")


def wait_for(predicate, timeout=10):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = predicate()
        if result:
            return result
        time.sleep(0.08)
    raise RuntimeError(f"timeout at {predicate.__code__.co_firstlineno}")


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(14)
        except sp.TimeoutExpired:
            proc.kill()
            proc.wait()


def api(path, body=None):
    url = "http://127.0.0.1:18791/api/" + path
    req = urllib.request.Request(url, headers={"X-Lab": "1", "Content-Type": "application/json"})
    if body is not None:
        req.data = json.dumps(body).encode()
    with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req, timeout=3) as response:
        return json.load(response)


def status():
    return api("physical/status")


def test(lab, gateway, nft, dhcp, sfu=None, peer=None):
    isolated()
    with tempfile.TemporaryDirectory(prefix="lk-physical-") as tmp, contextlib.ExitStack() as stack:
        state = Path(tmp)

        def spawn(args, **options):
            proc = sp.Popen(args, cwd=tmp, **options)
            stack.callback(stop, proc)
            return proc

        def create_ns():
            child = spawn(["unshare", "--net", "--", "sleep", "180"])
            wait_for(lambda: namespace(child.pid) not in {namespace("self"), namespace(1)}, 3)
            return ["nsenter", "-t", str(child.pid), "-n", "--"]

        def run(ns, *args):
            if ns and namespace(ns[2]) in {namespace("self"), namespace(1)}:
                raise RuntimeError("unexpected namespace")
            sp.run(ns + list(args), check=True, cwd=tmp)

        def ip(ns, *args):
            run(ns, "ip", *args)

        def cable(left, a, right, b):
            ip([], "link", "add", a, "type", "veth", "peer", "name", b)
            for ns, iface in ((left, a), (right, b)):
                if ns:
                    ip([], "link", "set", iface, "netns", ns[2])
                ip(ns, "link", "set", iface, "up")

        integrated = os.getenv("LK_PHYSNET_BRIDGE") == "1"
        gw = create_ns()
        switch = gw if integrated else create_ns()
        for ns in ([[], gw] if integrated else [[], gw, switch]):
            ip(ns, "link", "set", "lo", "up")
        cable([], "qa", gw, "enp1s0")
        ip([], "addr", "add", "192.168.3.147/24", "dev", "qa")
        ip(gw, "addr", "add", "192.168.3.240/24", "dev", "enp1s0")
        if not integrated:
            cable(gw, "enp2s0", switch, "trunk")
        ip(switch, "link", "add", "bridge0", "type", "bridge", "vlan_filtering", "1", "vlan_default_pvid", "0")
        ip(switch, "link", "set", "bridge0", "up")
        if not integrated:
            ip(switch, "link", "set", "trunk", "master", "bridge0")
        phones = []
        for num in ("10", "20"):
            vlan, iface = "1" + num, "qa1" + num
            prefix = "10.61." + num
            phone = create_ns()
            phones.append(phone)
            ip(gw, "link", "add", "link", "bridge0" if integrated else "enp2s0", "name", iface, "type", "vlan", "id", vlan)
            ip(gw, "link", "set", iface, "up")
            ip(gw, "addr", "add", prefix + ".1/24", "dev", iface)
            port = "access" + num
            cable(switch, port, phone, "phone")
            ip(switch, "link", "set", port, "master", "bridge0")
            run(switch, "bridge", "vlan", "add", "dev", port, "vid", vlan, "pvid", "untagged")
            if integrated:
                run(switch, "bridge", "link", "set", "dev", port, "isolated", "on")
                run(switch, "bridge", "vlan", "add", "dev", "bridge0", "vid", vlan, "self")
            else:
                run(switch, "bridge", "vlan", "add", "dev", "trunk", "vid", vlan)
            ip(phone, "addr", "add", prefix + ".20/24", "dev", "phone")
            ip(phone, "route", "add", "default", "via", prefix + ".1")
        for iface in ("enp1s0", "qa110", "qa120"):
            run(gw, "sysctl", "-q", "-w", f"net.ipv4.conf.{iface}.forwarding=1")
        run(gw, "nft", "-c", "-f", nft)
        run(gw, "nft", "-f", nft)
        if shutil.which("dnsmasq"):
            run(gw, "dnsmasq", "--test", "--conf-file=" + dhcp)
        else:
            print("dnsmasq unavailable; using static fixture addresses", flush=True)
        udp = stack.enter_context(socket.socket(socket.AF_INET, socket.SOCK_DGRAM))
        udp.bind(("192.168.3.147", 17882))
        udp.settimeout(.2)
        uplink = {}
        failure = []
        finished = threading.Event()

        def echo():
            try:
                while not finished.is_set():
                    try:
                        buf, remote = udp.recvfrom(2048)
                    except socket.timeout:
                        continue
                    if remote[0] != "192.168.3.240":
                        failure.append("unexpected NAT path")
                        return
                    uplink[buf[0]] = uplink.get(buf[0], 0) + 1
                    udp.sendto(buf, remote)
            except OSError:
                pass

        listener = threading.Thread(target=echo, daemon=True)
        listener.start()
        probes = [spawn(phone + [sys.executable, "-I", "-c", PROBE, str(i)])
                  for i, phone in enumerate(phones)]
        counter = lambda n: (state / str(n)).stat().st_size
        wait_for(lambda: all((state / str(n)).exists() and counter(n) >= 5 for n in (0, 1)))
        print("PASS two access ports, VLAN bridge, forwarding and QA-only NAT", flush=True)
        run([], gateway, "pair", "-out", "pair", "-controller", "192.168.3.147:19447", "-sfu", "192.168.3.147")
        server_args = [lab, "serve", "-gateway-dir", "pair/controller", "-state", "lab-data",
                       "-sfu", "/bin/true", "-browser", "/bin/true", "-session", "/bin/true"]
        server = spawn(server_args)
        args = ["-dir", "pair/gateway", "-state", "recovery"]
        run(gw, gateway, "check", *args)
        agent = spawn(gw + [gateway, "serve"] + args)

        def online():
            try:
                return status()["agent"]["online"]
            except urllib.error.URLError:
                return False

        wait_for(online)
        assert not status()["agent"]["enabled"]
        stop(agent)
        cfg = state / "pair/gateway/gateway.json"
        doc = json.loads(cfg.read_text())
        doc["enabled"] = True
        doc["managed"] = True
        if integrated:
            doc["network"]["bridge"] = {
                "device": "switch", "interface": "bridge0",
                "ports": [dict(label="P1", interface="access10", home="a", allow=["b"])]
            }
        cfg.write_text(json.dumps(doc))
        run(gw, gateway, "check", *args)
        agent = spawn(gw + [gateway, "serve"] + args)
        wait_for(lambda: status()["agent"]["enabled"], 12)
        assert all(p["up"] and p["rxBytes"] for p in status()["agent"]["ports"])
        print("PASS mutual TLS, monitor-only startup and real gateway counters", flush=True)
        view = api("physical/network")
        assert view["managed"] and [p["vlan"] for p in view["agent"]["ports"]] == [110, 120]
        design = {k: view[k] for k in ("revision", "mode", "network")}
        design["network"]["devices"].append(dict(id="phone-a", kind="client", name="A", ip="10.61.10.20"))
        design["network"]["connections"].append({"from": "phone-a", "to": "ap-1"})
        design["network"]["connections"][2]["scope"] = "clients"
        saved = api("physical/network", design)
        view = api("physical/network")
        assert not view["current"] and not view["problems"], view["problems"]
        revision = saved["revision"]
        publish = api("physical/network/publish", dict(revision=revision, fingerprint=view["fingerprint"], confirm=True))
        wait_for(lambda: api("physical/network")["current"])
        receipt = api("physical/network")["deployments"][0]
        assert receipt["id"] == publish["id"] and receipt["state"] == "applied"
        policy = json.loads((state / "recovery/policy.json").read_text())
        assert policy["rules"][0]["clients"] == ["10.61.10.20"]
        print("PASS gateway read-back, policy deployment, receipt and durable client scope", flush=True)
        plan = api("catalog")["blank"]
        plan.update(durationMs=4500, timeline=[
            {"atMs": 0, "link": "wifi", "down": {"blocked": True}},
            {"atMs": 3000, "link": "wifi", "down": {}}])
        body = dict(plan=plan, link="wifi", target="a", client="10.61.10.20",
                    revision=revision, direction="down", live=True, joinId="isolated",
                    expectedSubnet="10.61.10.0/24")
        for unregistered in ("", "10.61.10.21"):
            bad = dict(body, client=unregistered)
            bad["fingerprint"] = api("physical/preview", bad)["fingerprint"]
            try:
                api("physical/run", bad)
                raise AssertionError("unregistered traffic was accepted")
            except urllib.error.HTTPError as err:
                assert err.code == 409
        preview = api("physical/preview", body)
        body.update(fingerprint=preview["fingerprint"])
        run_id = api("physical/run", body)["id"]
        wait_for(lambda: (status()["active"] or {}).get("state") == "running")
        before = counter(0), counter(1), uplink[0]
        time.sleep(.5)
        assert counter(0) == before[0] and counter(1) > before[1] and uplink[0] > before[2]
        wait_for(lambda: not status()["active"])
        report = api("physical/runs/" + run_id)
        assert report["state"] == "completed" and len(report["confirmedMs"]) == 2, report["state"]
        assert report["down"]["drops"] > 0 and report["up"]["drops"] == 0
        assert counter(0) > before[0] and not failure
        print("PASS real API replay, independent control phone, timings(ms)", report["confirmedMs"],
              "downlink drops", report["down"]["drops"], flush=True)
        if integrated:
            # Explicitly change both policies before allowing a whole-port move.
            move = {"from": "a", "to": "b", "durationMs": 6000, "revision": revision}
            assert api("physical/switch/preview", move)["blocked"]
            design["revision"] = revision
            design["network"]["connections"][2]["scope"] = "all"
            revision = api("physical/network", design)["revision"]
            view = api("physical/network")
            api("physical/network/publish", dict(revision=revision, fingerprint=view["fingerprint"], confirm=True))
            wait_for(lambda: api("physical/network")["current"])
            move.update(revision=revision, confirm=True, live=True)
            preview = api("physical/switch/preview", move)
            assert not preview.get("blocked"), preview.get("blocked")
            move.update(fingerprint=preview["fingerprint"])

            def access_vlan():
                output = sp.check_output(gw + ["bridge", "-j", "vlan", "show", "dev", "access10"])
                return json.loads(output)[0]["vlans"][0]["vlan"]

            assert access_vlan() == 110
            move_id = api("physical/switch/run", move)["id"]
            wait_for(lambda: (status()["active"] or {}).get("state") == "running")
            assert access_vlan() == 120
            a, b = counter(0), counter(1)
            time.sleep(.35)
            assert counter(0) == a and counter(1) > b
            # A temporary address in the destination subnet must resolve the
            # gateway's MAC but not the other test station, even on one VLAN.
            ip(phones[0], "addr", "add", "10.61.20.21/24", "dev", "phone")
            run(phones[0], sys.executable, "-I", "-c", ISOLATION)
            def neighbors():
                data = sp.check_output(phones[0] + ["ip", "-j", "neigh", "show", "dev", "phone"])
                return {n["dst"]: n.get("lladdr") for n in json.loads(data)}
            wait_for(lambda: neighbors().get("10.61.20.1"), 2)
            addresses = neighbors()
            assert "10.61.20.20" in addresses and not addresses["10.61.20.20"]
            assert access_vlan() == 120 and counter(1) > b
            ip(phones[0], "addr", "del", "10.61.20.21/24", "dev", "phone")
            print("PASS isolated access ports deny direct L2 traffic on the shared test VLAN", flush=True)
            wait_for(lambda: not status()["active"])
            result = api("physical/runs/" + move_id)
            assert result["state"] == "completed" and result["move"]["newVlan"] == 120
            assert access_vlan() == 110
            wait_for(lambda: counter(0) > a + 3)
            assert not (state / "recovery/access-v1.json").exists()
            print("PASS local Linux bridge P1 110 -> 120 -> 110, control phone stayed online", flush=True)
            # Simulate an ungraceful service failure. ExecStopPost must be able
            # to restore the port without a working enrollment or a controller.
            move["durationMs"] = 15000
            move["fingerprint"] = api("physical/switch/preview", move)["fingerprint"]
            crash_id = api("physical/switch/run", move)["id"]
            wait_for(lambda: (status()["active"] or {}).get("state") == "running")
            assert access_vlan() == 120
            agent.kill()
            agent.wait(5)
            assert (state / "recovery/access-v1.json").is_file()
            run(gw, gateway, "cleanup", "-dir", "no-identity", "-state", "recovery")
            assert access_vlan() == 110
            assert not (state / "recovery/access-v1.json").exists()
            a = counter(0)
            wait_for(lambda: counter(0) > a + 3)
            agent = spawn(gw + [gateway, "serve"] + args)
            wait_for(lambda: not status()["active"] and online() and status()["policyReady"], 15)
            assert api("physical/runs/" + crash_id)["state"] == "expired"
            print("PASS agent kill during VLAN move, standalone cleanup and policy recovery", flush=True)
            body.update(revision=revision)
        plan.update(durationMs=30000, timeline=plan["timeline"][:1])
        body["fingerprint"] = api("physical/preview", body)["fingerprint"]
        api("physical/run", body)
        wait_for(lambda: (status()["active"] or {}).get("state") == "running")
        stop(server)
        frozen = counter(0)
        time.sleep(.4)
        assert counter(0) == frozen
        wait_for(lambda: counter(0) > frozen + 3, 9)
        assert not (state / "recovery/physnet-v1.json").exists()
        stop(agent)
        run(gw, gateway, "check", *args)
        print("PASS lease expiry after controller loss, data flow and clean interfaces restored", flush=True)
        for probe in probes:
            stop(probe)
        finished.set()
        listener.join(2)
        assert not listener.is_alive()
        udp.close()
        if sfu and peer:
            spawn(server_args)
            agent = spawn(gw + [gateway, "serve"] + args)
            wait_for(online)
            assert api("physical/network")["current"]
            livekit_call(state, spawn, phones, sfu, peer, body)
            stop(agent)
            run(gw, gateway, "check", *args)


def livekit_call(state, spawn, phones, sfu, peer, body):
    # The private fixture uses WS on the allowed signaling port. No production
    # credentials, DNS, public STUN servers, audio devices or proxy settings.
    key, secret = "qa" + secrets.token_hex(8), secrets.token_hex(32)
    env = {"PATH": os.environ["PATH"], "HOME": str(state), "LK_PHYSNET_TEST": "1"}
    config = f"""port: 9443
bind_addresses: ["192.168.3.147"]
rtc:
  node_ip: 192.168.3.147
  use_external_ip: false
  udp_port: 17882
  tcp_port: 17881
  ips:
    includes: ["192.168.3.147/32"]
  stun_servers: ["192.168.3.147:17882"]
keys:
  {key}: {secret}
logging:
  level: error
"""
    node = spawn([sfu], env=dict(env, LIVEKIT_CONFIG=config,
                                 OBSERVER_URL="http://127.0.0.1:27990",
                                 OBSERVER_INGEST_KEY=secrets.token_hex(32)),
                 stdout=sp.DEVNULL, stderr=sp.DEVNULL)

    def ready():
        assert node.poll() is None, "private QA SFU exited"
        with socket.socket() as sock:
            sock.settimeout(.4)
            return sock.connect_ex(("192.168.3.147", 9443)) == 0

    wait_for(ready, 15)
    clients, paths = [], []
    for phone, name in zip(phones, ("a", "b")):
        output = state / ("rtp-" + name)
        paths.append(output)
        with output.open("wb") as log:
            client = spawn(phone + [peer], env=env, stdin=sp.PIPE, stdout=log)
        clients.append(client)
        with client.stdin:
            client.stdin.write(json.dumps(dict(key=key, secret=secret, id=name)).encode())

    def arrivals(path):
        assert all(p.poll() is None for p in clients), "private RTC client exited"
        data = path.read_bytes().split(b"\n")
        return [int(stamp) for stamp in data[:-1]]

    wait_for(lambda: all(len(arrivals(path)) >= 45 for path in paths), 20)
    print("PASS two independent VLAN phones exchanged LiveKit Opus RTP", flush=True)
    body["plan"].update(durationMs=5200, timeline=[
        {"atMs": 0, "link": "wifi", "down": {"blocked": True}},
        {"atMs": 2600, "link": "wifi", "down": {}}])
    body["joinId"] = "isolated-opus"
    body["fingerprint"] = api("physical/preview", body)["fingerprint"]
    start = [len(arrivals(path)) - 1 for path in paths]
    run_id = api("physical/run", body)["id"]
    wait_for(lambda: (status()["active"] or {}).get("state") == "running")
    wait_for(lambda: not status()["active"], 15)
    result = api("physical/runs/" + run_id)
    assert result["state"] == "completed" and len(result["confirmedMs"]) == 2
    assert result["down"]["drops"] > 0 and result["up"]["drops"] == 0
    before = [len(arrivals(path)) for path in paths]
    wait_for(lambda: all(len(arrivals(p)) >= n + 10 for p, n in zip(paths, before)), 5)
    samples = [arrivals(p)[i:] for p, i in zip(paths, start)]
    gap_a, gap_b = [max(b - a for a, b in zip(ts, ts[1:])) for ts in samples]
    assert gap_a >= 1900 and gap_b < 600, (gap_a, gap_b)
    assert len(samples[1]) >= len(samples[0]) + 65, "control phone lost media"
    print("PASS isolated LiveKit RTP gap A/B (ms)", gap_a, gap_b,
          "packets A/B", *(len(ts) for ts in samples), "and automatic recovery", flush=True)
    for client in clients:
        stop(client)
    stop(node)


ISOLATION = """
import socket, time
with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
    s.bind(("10.61.20.21", 0))
    for dst in ("10.61.20.1", "10.61.20.20"):
        s.sendto(b'qa', (dst, 17882))
    time.sleep(.4)
"""

PROBE = """
import socket, sys, time
i = int(sys.argv[1])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(.035)
with open(str(i), 'ab', buffering=0) as log:
    for _ in range(2200):
        s.sendto(bytes([i]) * 1200, ('192.168.3.147',17882))
        try:
            buf, _ = s.recvfrom(2048)
            if buf[0] == i:
                log.write(b'x')
        except socket.timeout:
            pass
        time.sleep(.025)
"""

if __name__ == "__main__":
    if not __debug__ or len(sys.argv) not in (5, 7):
        raise SystemExit("usage: physical_linux.py LAB GATEWAY QA_NFT DNSMASQ_CONF [QA_SFU PHYSICAL_PEER]")
    test(*(str(Path(f).resolve(strict=True)) for f in sys.argv[1:]))
