# Two virtual phones on Proxmox VE

[简体中文](pve.zh-CN.md) · [Scenario editor](guide.md) · [Physical gateway](physical.md)

The lab host runs the controller and an on-demand LiveKit SFU. One small Debian guest runs a Linux bridge, two test subnets, the gateway agent and two synthetic Opus endpoints. The setup exercises real signaling, ICE, DTLS, SRTP, Linux queueing and recovery without a Wi-Fi purchase. It does not measure radio interference, roaming, audio playback quality or a mobile SDK.

![Two virtual phones receiving Opus during an active downlink test](images/pve-call.png)

## Run a test

1. Open **Network lab → PVE virtual network**, or **Preview on PVE** to carry an unsaved scenario into a new tab. The two routes are `/lab/pve/physical.html` and `/lab/pve/devices.html` behind the existing lab proxy. Standalone deployments omit `/lab`.
2. On a new installation, check **Devices & topology → Review & deploy**. Check both devices, the two VLANs, the permitted scope and the three-hundred-second upper bound. Publish and wait for an applied receipt. The dedicated PVE enrollment enables only the two synthetic links. The policy remains local to this gateway.
3. Click **Start call**. Wait for **Receiving** on A and B. Select A, registered client **Virtual A**, **Burst loss and recovery**, link `wifi` and **Downstream**. Preview and confirm the live test. A rehearsal only advances the clock.
4. Leave the call open while the controller checks for media after gateway cleanup. Open the report to compare RTP counts, maximum inter-packet gaps, SFU observations and confirmed step times. Download the JSON or load the plan for replay. Use **End call** afterwards. A call ends after ten minutes. The browser can be closed without stopping the shared lab.
5. For a different experiment, use **Devices & topology** to move switch port P1 from VLAN 110 to 120 temporarily. The address on A stays fixed. A loses its working path. B keeps its network connection but can no longer receive A's media. The switch port returns to its original VLAN at the end or on lease expiry.

**Stop** cancels the active network test. **End call** stops the SFU. An already scheduled gateway test has its own deadline and cleanup. There is one shared virtual call and one network test at a time. Keep the lab operator-only.

## Topology and reporting

```mermaid
flowchart LR
  Browser["Operator · existing LAN or HTTPS proxy"] --> Lab["Lab controller · Linux host"]
  subgraph VM["Debian guest 104"]
    A["A · 10.61.10.20"] ---|"P1 · VLAN 110"| Bridge["Linux bridge · isolated ports"]
    B["B · 10.61.20.20"] ---|"P2 · VLAN 120"| Bridge
    Bridge --- Gateway["qa110 / qa120 · tc + IFB · nftables"]
  end
  Gateway -->|"QEMU user networking · TCP 19447 · mutual TLS"| Lab
  Lab -->|"loopback signaling and local collection"| SFU["Short-lived SFU"]
  Gateway <-->|"UDP 19448 · WebRTC"| SFU
```

The host address and ports come from the enrollment. The listener checks the private source IP before TLS. Each peer certificate can request only its own room token and use the corresponding signaling endpoint. The gateway certificate has a different role. The SFU runs with disposable credentials. The guest firewall allows the console, the controller and the dedicated media path. Signaling and control traffic are outside the media filters. A port move interrupts the entire link.

The scenario library is shared. Hardware inventory, the applied policy, version history and reports are separate. PVE stores the latest 50 tests under `<state>/pve`. The SFU sends rows in Observer format to an authenticated loopback collector. Reports use an allowlist of fields and map known session IDs to the virtual client names. The synthetic rooms stay out of the main Observer meeting list.

| Field | Interpretation |
| --- | --- |
| `confirmedMs` | Actual offsets on the gateway clock. |
| `controlStart`, `samples[].control` | The most recently reported gateway HTTPS request duration and consecutive failures, recorded one heartbeat later. Failed requests are excluded from the peak. A successful request includes local processing time. A warning at 250 ms or any failure flags possible interference outside the media filters. |
| `up.drops`, `down.drops` | Queue drops, including overflow. These counts and RTP loss are different measurements. |
| `burstModel: "gemodel"` | The gateway used [NetEm Gilbert–Elliott loss](https://www.man7.org/linux/man-pages/man8/netem.8.html). Burst length is a target mean. Short tests can vary. An absent field gives no evidence about the model. |
| `virtualStart`, `samples[].virtual` | Call counters at the start and during the run. `gapMs` is packet age at sampling time. `longestMs` is the maximum gap since this call began. |
| `missedPolls`, `reconnects` | Failed control requests and connection retries, counted separately. A returning phone keeps in-memory counters for the same grant. Process restarts lose unsent measurements. |
| `sfuRows` | SFU rows received during this measurement window. Signal traffic and Opus media are separate. A reported interval may overlap a boundary. |
| `recovery` | After normal completion, the gateway acknowledges cleanup immediately. The controller waits up to eight seconds for both phones to report fresh RTP, or 25 seconds after a port move lasting at least six seconds. The extra observation time allows a new ICE negotiation after lease expiry. `checkedAt - removedAt` includes sampling and signaling delay. Older and interrupted runs may have no recovery check. |

A media test requires a call with two fresh heartbeats, known media on both sides and enough time to finish. The controller checks again on dispatch. The gateway lease expires after six seconds without renewal. The recovery window never extends the network lease. The virtual phone lease stops media during prolonged control loss. The same call can resume on the next valid grant. A stopped controller, lost gateway lease or expired call terminates the private SFU.

## Install on a fresh guest

[Proxmox VM configuration](https://pve.proxmox.com/pve-docs/qm.1.html) and [QEMU networking](https://www.qemu.org/docs/master/system/invocation.html) describe the guest and network options. This specific kit targets a fresh Debian 13 amd64 KVM guest named `lk-lab-104` with 1 GiB RAM, two vCPUs and 6 GiB disk. The guest must have no regular bridged adapters or PCI passthrough. Leave all hypervisor bridges and production NICs unchanged. Configure only the following additional QEMU arguments on this dedicated guest after confirming the local console port is free.

```text
-netdev user,id=lkconsole,hostfwd=tcp:127.0.0.1:10422-10.0.2.15:22 -device virtio-net-pci,netdev=lkconsole,mac=52:54:00:4c:4b:68
```

Use static `10.0.2.15/24` on `ens3`, no DHCP, no default route and no IPv6 router advertisements. Use SSH keys and bind SSH to this address. Keep access to the hypervisor console. The guest needs systemd, Python 3, iproute2, nftables, OpenSSL, procps and the distribution's VLAN, veth, bridge, IFB, NetEm, flower and mirred support. The [network helper](../deploy/pve/network.py) rejects a different guest, MAC, existing routes, bridges or firewall configuration. Never apply it on the hypervisor. The guest uses fixed IPs and no DNS or DHCP services.

Build the offline kit from the repository on the development machine.

```sh
node scripts/package-pve.mjs
```

On a trusted machine, verify and unpack the kit in an empty private directory. The controller still needs the regular [browser, bundle and observed SFU](guide.md#build). Links to other guides and source files refer to the source checkout. Substitute the controller host and the private source address actually observed after NAT.

```sh
umask 077
sha256sum -c lk-pve-linux-amd64.tgz.sha256
tar -xzf lk-pve-linux-amd64.tgz
sha256sum -c SHA256SUMS
chmod 755 lab lab-peer lab-gateway
./lab-gateway pair -out private-pair -controller 192.168.3.147:19447 \
  -pve-source 192.168.3.109 -pve-udp 19448
```

- Transfer **only** `private-pair/controller/` to a private controller directory on the lab server. Set `LK_LAB_PVE_DIR` or `-pve-gateway-dir` to this directory. Use the new `lab` binary, its normal working directory, browser and SFU flags. Restart only the idle lab service. The ordinary `-gateway-dir` stays independent and needs a different listening port.
- On the guest, unpack the verified public kit. Copy **only** the `gateway`, `peer-a` and `peer-b` directories from the pair to the kit root beside `lab-gateway`. Protect the staging directory with mode 0700. Run `sh deploy/pve/install.sh` as root there once. The installer creates three separate service accounts. Only the gateway agent gets `CAP_NET_ADMIN`. Verify the services, then remove the temporary copies of their credentials. Renew the entire enrollment before its one-year expiry or when addressing changes.
- On both hosts verify the time and actual IPs. The hypervisor console forward is loopback-only. The controller's existing trusted proxy or authenticated QA portal remains responsible for operator access.

## Verify and roll back

Use the following checks in the guest.

```sh
systemctl is-active lk-pve-network lk-lab-gateway lk-pve-peer@a lk-pve-peer@b
bridge vlan show
ip -n lk-a route
ip -n lk-b route
nft list table inet lk_virtual
tc qdisc show dev qa110
tc qdisc show dev qa120
```

On the controller, run **one** opt-in test at a time while the lab is idle. `--publish-initial` is restricted to the reviewed initial design. Omit it for normal operation. The other modes move only the guest's P1 port for 3.5 or 10.5 seconds.

```sh
LK_PVE_TEST=1 python3 -I tests/pve_linux.py --publish-initial
LK_PVE_TEST=1 python3 -I tests/pve_linux.py --switch-only
LK_PVE_TEST=1 python3 -I tests/pve_linux.py --lease-loss
```

To validate loss distributions without the LAN, build `go test -c -o physnet.test ./internal/physnet` for Linux. On the dedicated guest run `LK_PHYSNET_TEST=1 unshare --net -- ./physnet.test -test.run '^TestIsolatedBurstLoss$' -test.v`. This uses only loopback inside an empty disposable network namespace. It compares the kernel drop counter with missing sequence numbers for each of six 40,000-packet stages.

The optional browser checks in `tests/pve.cjs` and `tests/pve-live.cjs` use Chrome and the local Playwright installation. Set `LAB_PVE_URL` to the trusted HTTP lab root, including a trailing slash. The live check also requires `LK_PVE_TEST=1`. It creates one short call, applies the burst-loss preset to A and cleans up the call it started.

For rollback, stop the network test and end the call. Stop and disable `lk-pve-peer@a`, `lk-pve-peer@b` and `lk-lab-gateway` before `lk-pve-network`. Remove only the PVE controller flag or service drop-in and restart the idle lab. Keep the data directory. A later hardware gateway should have its own enrollment and its own port. See the [physical wiring guide](physical-wiring.zh-CN.md).
