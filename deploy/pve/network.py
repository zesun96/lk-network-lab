"""Build exactly two test links in the dedicated, NIC-free KVM guest."""

import ipaddress
import json
import os
from pathlib import Path
import socket
import subprocess as sp
import sys

ROOT = Path(__file__).resolve().parent
MARKER = Path("/run/lk-pve-network.json")
PHONES = (("a", "10"), ("b", "20"))


def run(*args, data=None, check=True):
    return sp.run(args, input=data, stdout=sp.PIPE, text=True, check=check).stdout.strip()


def guard():
    if (os.geteuid() != 0 or socket.gethostname() != "lk-lab-104"
            or run("systemd-detect-virt", "--vm") != "kvm"
            or Path("/sys/class/net/ens3/address").read_text().strip() != "52:54:00:4c:4b:68"
            or "10.0.2.15/24" not in run("ip", "-4", "-o", "addr", "show", "dev", "ens3")):
        raise SystemExit("Expected the isolated KVM guest with a QEMU user-mode console")


def settings():
    cfg = json.loads(Path("/etc/lk-gateway/gateway.json").read_text())
    net = cfg["network"]
    host = ipaddress.IPv4Address(net["server"])
    control = int(cfg["controller"].rsplit(":", 1)[1])
    media = int(net["udp"])
    if (not any(host in ipaddress.ip_network(x) for x in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))
            or host in ipaddress.ip_network("10.0.2.0/24")
            or host in ipaddress.ip_network("10.61.0.0/16")
            or cfg["controller"] != f"https://{host}:{control}"
            or not all(1024 <= n <= 65535 for n in (control, media))):
        raise SystemExit("Invalid private virtual lab settings")
    return str(host), control, media


def shutdown():
    if not MARKER.exists():
        return
    state = json.loads(MARKER.read_text())
    # The marker exists only after confirming this guest had no other links,
    # namespaces, host route or firewall tables before provisioning.
    for name in ("qa110", "qa120", "ens3"):
        if Path(f"/sys/class/net/{name}").exists():
            run("sysctl", "-qw", f"net.ipv4.conf.{name}.forwarding=0")
    for name, _ in PHONES:
        if Path("/run/netns/lk-" + name).exists():
            run("ip", "netns", "delete", "lk-" + name)
    if Path("/sys/class/net/bridge0").exists():
        run("ip", "link", "delete", "bridge0", "type", "bridge")
    for link in ("access10", "access20"):
        if Path("/sys/class/net/" + link).exists():
            run("ip", "link", "delete", link, "type", "veth")
    route = state["host"] + "/32"
    if run("ip", "-4", "route", "show", "exact", route):
        run("ip", "route", "delete", route, "via", "10.0.2.2", "dev", "ens3")
    if "table inet lk_virtual" in run("nft", "list", "tables").splitlines():
        run("nft", "delete", "table", "inet", "lk_virtual")
    MARKER.unlink()


def start():
    host, control, media = settings()
    links = {x["ifname"] for x in json.loads(run("ip", "-j", "link"))}
    if (MARKER.exists() or links != {"lo", "ens3"} or run("ip", "netns", "list")
            or run("nft", "list", "tables") or run("ip", "-4", "route", "show", "default")
            or run("ip", "-4", "route", "show", "exact", host + "/32")
            or run("sysctl", "-n", "net.ipv4.conf.ens3.forwarding") != "0"):
        raise SystemExit("Refusing to replace existing networking")
    rules = (f"define server = {host}\ndefine control = {control}\ndefine media = {media}\n"
             + (ROOT / "guest.nft").read_text())
    run("nft", "-c", "-f", "-", data=rules)
    MARKER.write_text(json.dumps({"host": host}))
    try:
        run("nft", "-f", "-", data=rules)
        run("ip", "route", "add", host + "/32", "via", "10.0.2.2", "dev", "ens3")
        run("ip", "link", "add", "bridge0", "type", "bridge", "vlan_filtering", "1", "vlan_default_pvid", "0")
        run("ip", "link", "set", "bridge0", "up")
        for name, num in PHONES:
            ns, port, vid = "lk-" + name, "access" + num, "1" + num
            subnet, iface = "10.61." + num, "qa" + vid
            run("ip", "netns", "add", ns)
            run("ip", "link", "add", "link", "bridge0", "name", iface, "type", "vlan", "id", vid)
            run("ip", "link", "set", iface, "up")
            run("ip", "addr", "add", subnet + ".1/24", "dev", iface)
            run("ip", "link", "add", port, "type", "veth", "peer", "name", "phone", "netns", ns)
            run("ip", "link", "set", port, "master", "bridge0")
            run("bridge", "link", "set", "dev", port, "isolated", "on")
            run("bridge", "vlan", "add", "dev", port, "vid", vid, "pvid", "untagged")
            run("bridge", "vlan", "add", "dev", "bridge0", "vid", vid, "self")
            run("ip", "link", "set", port, "up")
            run("ip", "-n", ns, "link", "set", "lo", "up")
            run("ip", "-n", ns, "link", "set", "phone", "up")
            run("ip", "-n", ns, "addr", "add", subnet + ".20/24", "dev", "phone")
            run("ip", "-n", ns, "route", "add", host + "/32", "via", subnet + ".1")
        for name in ("qa110", "qa120", "ens3"):
            run("sysctl", "-qw", f"net.ipv4.conf.{name}.forwarding=1")
    except BaseException:
        shutdown()
        raise


if __name__ == "__main__":
    guard()
    if sys.argv[1:] == ["up"]:
        start()
    elif sys.argv[1:] == ["down"]:
        shutdown()
    elif sys.argv[1:] == ["controller"]:
        address, port, _ = settings()
        print(f"LK_PVE_CONTROLLER={address}:{port}")
    elif sys.argv[1:] != ["check"]:
        raise SystemExit("Expected check, up, down or controller")
