# Physical Wi-Fi lab

[中文接入手册](physical.zh-CN.md) · [Wiring diagrams](physical-wiring.html) · [Lab guide](guide.md)

Open **Physical network** from the scenario editor. Choose **Edit topology** to label the ports, VLANs and SSIDs. Select a path and preview **Burst loss and recovery**. **Start rehearsal** runs the timeline and saves a report without touching network traffic. **Preview on hardware** transfers an unsaved editor draft. You can also import a scenario or an Observer `lk-trace-v1` JSON file.

## Dedicated gateway

Use a spare Linux gateway with a separate QA uplink and an 802.1Q trunk. Bridge AP A to VLAN 110 and AP B to VLAN 120 on a managed switch. Three physical interfaces allow direct wiring without the switch. Each test port needs its own IPv4 subnet. The topology editor records wiring and never writes switch or AP configuration.

1. Build the gateway with `node scripts/package-gateway.mjs amd64` or use `arm64`. Extract the archive in an empty directory and run `sha256sum -c SHA256SUMS`. Install `bin/lab-gateway` with mode 0755. The package contains no private keys.
2. On the controller, run `lab-gateway pair -out state/enrollment -controller 192.168.3.147:19447 -sfu 192.168.3.147` using your private addresses. Keep the controller identity private. Transfer only `state/enrollment/gateway/` securely to `/etc/lk-gateway/` on the gateway. Renew both identities together within one year. Restrict the listener to the gateway.
3. Run the existing lab with `-gateway-dir state/enrollment/controller` or set `LK_LAB_GATEWAY_DIR`. Without an enrollment the listener stays off. Limit UI access to authorized operators. The separate TLS listener authenticates the gateway, not browser users.
4. Review the [wiring procedure](physical-wiring.zh-CN.md) and the [example files](../deploy/physical/example/) on a dedicated device with local console access. They block SSH and Internet access. Do not apply them on the controller, office router or SFU. Confirm `network.ports` matches only tester-facing interfaces. The defaults are `a` → `qa110` and `b` → `qa120`.
5. Run `lab-gateway validate` and `lab-gateway check`. Start the [service](../deploy/physical/lk-lab-gateway.service) with `enabled` set to `false`. The service uses a dedicated `lk-gateway` account with read-only access to the configuration, a private state directory and `CAP_NET_ADMIN`. Confirm both port counters during a direct QA call. [Wi-Fi and switch telemetry](physical-metrics.zh-CN.md) is optional.
6. After checking isolation and recovery, set `enabled` to `true` locally and restart the agent. Start with one specific client IPv4 and one direction. Leaving the client blank selects all matching clients on that port. A live test can interrupt a call.

One run maps one scenario link to one gateway port for 3–300 seconds. Only direct IPv4 QA media for the configured SFU and media ports is eligible. The default is UDP 17882 and TCP 17881. Signaling, SDK actions and routing changes are excluded. The gateway checks matching traffic, applies the steps locally and starts cleanup when the run ends or its six-second lease expires. Closing the browser leaves the schedule running. Use **Stop** to end it early.

**Run history** retains up to 50 reports. Download the JSON to compare planned steps, confirmations, gateway counts and optional station readings with Observer by time and join ID. A rehearsal has no measured traffic. A port graph includes all port traffic. Gateway drops, wireless retries and WebRTC retransmissions measure different events.

For installation commands, commissioning checks, test coverage and limits see the [Chinese guide](physical.zh-CN.md).
