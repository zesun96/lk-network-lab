# Physical Wi-Fi lab

[中文接入手册](physical.zh-CN.md) · [Wiring diagrams](physical-wiring.html) · [Lab guide](guide.md)

For two synthetic phones on a dedicated KVM guest, see the [PVE virtual network](pve.md). Its devices, gateway identity and reports are separate. If the virtual gateway already uses TCP 19447, reserve a different free port such as 19457 for the physical gateway. Update the physical pairing command and its firewall rules together.

## Devices and topology

Open **Devices & topology** from the scenario editor. Start with a wiring template or an empty inventory. Add a phone with its current private IPv4 address, connect it to AP A, then edit the AP's connection to the switch. Assign port `a` and VLAN 110. Choose **Registered clients** and a 60-second limit. Keep B in **Monitor only** for comparison. Save the design and select the phone to open **Traffic control**. You can do all of this before buying equipment.

![Test phone on AP A with a path to the QA SFU and a searchable device inventory](images/devices.png)

The designer supports 512 devices, one gateway and eight controlled segments. Each device has at most one upstream connection. Saving checks the revision and keeps 20 previous designs. To roll back, restore an earlier version, review it and deploy it again. Asset addresses and SSIDs are labels. Client addresses select traffic, so verify the DHCP lease before each run.

**Review & deploy** compares the proposed rules with gateway readback. The agent verifies local port IDs, subnets and VLANs, stores the policy and acknowledges it. Review deployment history for errors or unconfirmed changes. Saving a design or deploying a policy never starts a test. The first save in the designer upgrades legacy wiring. Check inherited whole-link permissions before deployment. New templates default to monitoring.

## Rehearsal

Open **Physical network** from the scenario editor. Select a path and preview **Burst loss and recovery**. **Start rehearsal** runs the timeline and saves a report without touching network traffic. **Preview on hardware** transfers an unsaved editor draft. You can also import a scenario or an Observer `lk-trace-v1` JSON file.

Current gateways report `burstModel: "gemodel"` when a burst profile is applied. They use [NetEm Gilbert–Elliott loss](https://www.man7.org/linux/man-pages/man8/netem.8.html) with a target mean burst length. At very high loss rates the shortest achievable mean is one lost run per good packet. Compare measured drops over multiple runs. The browser relay also supports fixed-length bursts.

## Dedicated gateway

Use a spare Linux gateway with a separate QA uplink and an 802.1Q trunk. Bridge AP A to VLAN 110 and AP B to VLAN 120 on a managed switch. Three physical interfaces allow direct wiring without the switch. Each test port needs its own IPv4 subnet. The external switch and Wi-Fi settings are configured locally. For a software-controlled switch, use the three-NIC Linux bridge option below.

1. Build the gateway with `node scripts/package-gateway.mjs amd64` or use `arm64`. Extract the archive in an empty directory and run `sha256sum -c SHA256SUMS`. Install `bin/lab-gateway` with mode 0755. The package contains no private keys.
2. On the controller, run `lab-gateway pair -out state/enrollment -controller 192.168.3.147:19447 -sfu 192.168.3.147` using your private addresses. Keep the controller identity private. Transfer only `state/enrollment/gateway/` securely to `/etc/lk-gateway/` on the gateway. Renew both identities together within one year. Restrict the listener to the gateway.
3. Run the existing lab with `-gateway-dir state/enrollment/controller` or set `LK_LAB_GATEWAY_DIR`. Without an enrollment the listener stays off. Limit UI access to authorized operators. The separate TLS listener authenticates the gateway, not browser users.
4. Review the [wiring procedure](physical-wiring.zh-CN.md) and the [example files](../deploy/physical/example/) on a dedicated device with local console access. They block SSH and Internet access. Do not apply them on the controller, office router or SFU. Confirm `network.ports` matches only tester-facing interfaces. The defaults are `a` → `qa110` and `b` → `qa120`.
5. Run `lab-gateway validate` and `lab-gateway check`. Set `managed` to `true` in `gateway.json` and start the [service](../deploy/physical/lk-lab-gateway.service) with `enabled` set to `false`. The service uses a dedicated `lk-gateway` account with read-only access to the configuration, a private state directory and `CAP_NET_ADMIN`. Confirm both port counters during a direct QA call. [Wi-Fi and switch telemetry](physical-metrics.zh-CN.md) is optional.
6. After checking isolation and recovery, set `enabled` to `true` locally and restart the agent. Select **Review & deploy**, confirm the intended scope and wait for **Applied**. Start with one specific client IPv4 and one direction. Only **Entire link** allows leaving the client blank. A live test can interrupt a call.

One run maps one scenario link to one gateway port for 3–300 seconds. Only direct IPv4 QA media for the configured SFU and media ports is eligible. The default is UDP 17882 and TCP 17881. Signaling, SDK actions and routing changes are excluded. The gateway checks matching traffic, applies the steps locally and starts cleanup when the run ends or its six-second lease expires. Closing the browser leaves the schedule running. Use **Stop** to end it early.

**Run history** retains up to 50 reports. Download the JSON to compare planned steps, confirmations, gateway counts and optional station readings with Observer by time and join ID. A rehearsal has no measured traffic. A port graph includes all port traffic. Gateway drops, wireless retries and WebRTC retransmissions measure different events.

## Optional Linux bridge

Use a dedicated QA gateway with one uplink outside the bridge and two isolated access ports. Use the [bridge example](../deploy/physical/bridge/) in place of the trunk configuration. Reserve VLAN 110 for P1 and 120 for P2. Keep the VLAN devices, addressing, DHCP and firewall settings consistent. Copy the object in [bridge.json](../deploy/physical/bridge/bridge.json) into `network.bridge` in the local gateway configuration. The switch ID and socket labels must match the saved design.

A **Temporary VLAN change** requires both segments to allow the entire link and an explicit local mapping. It affects **all traffic on that access port**. The agent checks isolation and VLAN membership, then restores the original PVID when the test stops, finishes or loses its lease. Clients may need to renew their addresses. A changed interface identity or unrelated VLAN state requires local inspection. This feature does not configure vendor switches or force wireless roaming.

See the [commissioning guide](physical.zh-CN.md) and [device management, API and recovery procedures](devices.zh-CN.md).
