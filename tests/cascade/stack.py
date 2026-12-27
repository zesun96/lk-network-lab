"""Build an ephemeral, unrouted SFU test network inside the systemd sandbox."""

import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import tempfile
import time
from urllib.request import Request, build_opener, ProxyHandler

ROOT = Path(__file__).resolve().parent
REGIONS = ("syd", "usw", "fra")
BRIDGE_IP = "10.219.72.1"
RELAY_IP = "10.219.72.2"
COLLECTOR = f"http://{BRIDGE_IP}:8790"
ROOM = "qa-cascade"
OPENER = build_opener(ProxyHandler({}))
DROP = ["setpriv", "--reuid=65534", "--regid=65534", "--clear-groups",
        "--no-new-privs", "--bounding-set=-all", "--"]


def run(*argv):
    return subprocess.check_output(argv, text=True, timeout=10)


def request(url, method="GET", token=None):
    headers = {"Authorization": "Bearer " + token} if token else {}
    with OPENER.open(Request(url, headers=headers, method=method), timeout=5) as res:
        return res.read()


def api(replica, path):
    return f"http://{RELAY_IP}:{8080 + replica}{path}"


def sfu_ip(index):
    return f"10.219.72.{11 + index}"


def wait_for(url, process):
    end = time.monotonic() + 20
    while time.monotonic() < end:
        if process.poll() is not None:
            raise RuntimeError(f"component exited before ready on {url}")
        try:
            request(url)
            return
        except OSError:
            time.sleep(.2)
    raise TimeoutError(f"not ready on {url}")


def make_config(name, cfg):
    # A new private /tmp is mounted per run. Do not follow paths from workers.
    fd, path = tempfile.mkstemp(prefix=name, suffix=".yaml")
    with os.fdopen(fd, "w") as file:
        json.dump(cfg, file)
        file.flush()
        os.fchown(file.fileno(), 65534, 65534)
    return path


class Stack:
    def __init__(self, regions, case=""):
        # Compare the default lease with two bounded test profiles. These are
        # local experiment inputs and do not change any installed service.
        ttl, renew, reconcile = {
            "failover-fast": (4, 1, 1), "failover-long": (25, 3, 5),
        }.get(case, (10, 3, 5))
        self.timing = {"lease_ttl": f"{ttl}s", "lease_renew_interval": f"{renew}s",
                       "reconcile_interval": f"{reconcile}s"}
        self.regions = REGIONS[:regions]
        self.workers = {}
        self.namespaces = {}
        self.env = {}
        self.admin = secrets.token_hex(32)
        self.ingest = secrets.token_hex(32)

    def sandbox(self):
        if (os.stat("/proc/self/ns/net").st_ino == int(os.environ["PARENT_NETNS"])
                or [i["ifname"] for i in json.loads(run("ip", "-j", "link"))] != ["lo"]):
            raise RuntimeError("refusing to change networking outside PrivateNetwork")
        run("ip", "link", "set", "lo", "up")
        run("ip", "link", "add", "br0", "type", "bridge")
        run("ip", "addr", "add", BRIDGE_IP + "/24", "dev", "br0")
        run("ip", "link", "set", "br0", "up")
        for i, region in enumerate(self.regions):
            self.namespace(region, sfu_ip(i))
        if len(self.regions) > 1:
            self.namespace("relay", RELAY_IP)

    def namespace(self, name, address):
        proc = subprocess.Popen(["unshare", "--net", "--", "sleep", "490"])
        self.workers["ns-" + name] = proc
        own = os.readlink("/proc/self/ns/net")
        for _ in range(100):
            if os.readlink(f"/proc/{proc.pid}/ns/net") != own:
                break
            time.sleep(.01)
        else:
            raise TimeoutError("network namespace creation")
        ns = ["nsenter", "-t", str(proc.pid), "-n", "--"]
        self.namespaces[name] = ns
        port = "to-" + name
        run("ip", "link", "add", port, "type", "veth", "peer", "name", "eth0")
        run("ip", "link", "set", "eth0", "netns", str(proc.pid))
        run("ip", "link", "set", port, "master", "br0")
        run("ip", "link", "set", port, "up")
        run(*ns, "ip", "link", "set", "lo", "up")
        run(*ns, "ip", "addr", "add", address + "/24", "dev", "eth0")
        run(*ns, "ip", "link", "set", "eth0", "up")

    def spawn(self, name, binary, *args, ns=None, env=None, stream=False):
        cwd = tempfile.mkdtemp(prefix="worker-")
        os.chown(cwd, 65534, 65534)
        prefix = self.namespaces[ns] if ns else []
        args = prefix + DROP + [str(ROOT / binary), *args]
        worker_env = {"PATH": "/usr/bin:/bin", "HOME": cwd, "GOMAXPROCS": "8",
                      **(env or {})}
        proc = subprocess.Popen(args, cwd=cwd, env=worker_env, text=stream != "frames",
                                stdin=subprocess.PIPE if stream is True else subprocess.DEVNULL,
                                stdout=subprocess.PIPE if stream else subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL)
        self.workers[name] = proc
        return proc

    def start(self):
        self.sandbox()
        observer = self.spawn("collector", "qa-collector", env={
            "OBSERVER_ADDR": f"{BRIDGE_IP}:8790", "OBSERVER_ADMIN_KEY": self.admin,
            "OBSERVER_INGEST_KEY": self.ingest, "OBSERVER_FILE": "observations.jsonl"})
        wait_for(COLLECTOR + "/healthz", observer)
        for i, r in enumerate(self.regions):
            prefix = "LIVEKIT_" + r.upper()
            addr = sfu_ip(i)
            key, secret = "qa" + secrets.token_hex(8), secrets.token_hex(32)
            self.env.update({prefix + "_URL": f"ws://{addr}:7880",
                             prefix + "_API_KEY": key, prefix + "_API_SECRET": secret})
            config = make_config("sfu-", {
                "port": 7880, "bind_addresses": [addr], "keys": {key: secret},
                "rtc": {"node_ip": addr, "use_external_ip": False, "udp_port": 17882,
                        "tcp_port": 0, "ips": {"includes": [addr + "/32"]},
                        "stun_servers": [addr + ":17882"]},
                "room": {"enabled_codecs": [{"mime": v} for v in
                                            ("audio/opus", "video/VP8", "video/H264")]},
                "logging": {"level": "error"}})
            sfu = self.spawn("sfu-" + r, "qa-sfu", "--config", config, ns=r,
                             env={"OBSERVER_URL": COLLECTOR, "OBSERVER_INGEST_KEY": self.ingest})
            wait_for(f"http://{addr}:7880/", sfu)
        if len(self.regions) > 1:
            self.spawn("redis", "redis-server", "--save", "", "--appendonly", "no",
                       "--bind", "127.0.0.1", ns="relay", env={"LD_LIBRARY_PATH": str(ROOT)})
            self.spawn("nats", "nats-server", "-a", "127.0.0.1", ns="relay")
            self.relay(0)

    def relay(self, replica):
        regions = {}
        for r in self.regions:
            prefix = "LIVEKIT_" + r.upper()
            regions[r] = {"livekit_url": self.env[prefix + "_URL"],
                          "api_key_env": prefix + "_API_KEY",
                          "api_secret_env": prefix + "_API_SECRET"}
        name = "relay-" + str(replica)
        config = make_config("fanout-", {
            "instance_id": name, "regions": regions,
            "redis": {"address": "127.0.0.1:6379"},
            "nats": {"url": "nats://127.0.0.1:4222", "required": True},
            "http": {"listen": f"{RELAY_IP}:{8080 + replica}"},
            "relay": {"forward_video": True, "video_quality": "high",
                      "hide_destination_publisher": False, "forward_audio_level": True,
                      "room_separator": "@", **self.timing},
            "log": {"level": "warn", "format": "json"}})
        proc = self.spawn(name, "fanoutd", "-config", config, ns="relay", env=self.env)
        wait_for(api(replica, "/readyz"), proc)

    def audio(self):
        suite = self.spawn("suite", "fanout-check", "-test.v", "-test.timeout=300s",
                           stream=True, env={**self.env, "FANOUT_ADDR": api(0, "")})
        output, _ = suite.communicate(timeout=310)
        tests = {test: status for status, test in re.findall(
            r"^--- (PASS|FAIL|SKIP): (Test\w+) ", output, re.MULTILINE)}
        return {"tests": tests, "exit": suite.returncode,
                "passed": suite.returncode == 0 and len(tests) == 11
                and all(v == "PASS" for v in tests.values())}

    def close(self):
        for proc in reversed(self.workers.values()):
            if proc.poll() is None:
                proc.terminate()
        deadline = time.monotonic() + 3
        for proc in self.workers.values():
            try:
                proc.wait(max(.01, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


def main(case):
    size = {"single": 1, "dual": 2}.get(case, 3)
    stack = Stack(size, case)
    started = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    try:
        stack.start()
        if case == "audio":
            report = stack.audio()
        else:
            from measure import video
            report = video(stack, case)
            if case.startswith("failover"):
                report["timing"] = stack.timing
        print(json.dumps({"case": case, "startedUtc": started, **report}, separators=(",", ":")), flush=True)
        return 0 if report["passed"] else 1
    finally:
        stack.close()


if __name__ == "__main__":
    sys.exit(main(sys.argv[1]))
