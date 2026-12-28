// Explicit files only. Never package a local enrollment or live configuration.
import { copyFileSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";

export const pveFiles = [
  ...[
    "gateway.conf",
    "guest.nft",
    "install.sh",
    "lk-pve-network.service",
    "lk-pve-peer@.service",
    "network.py",
  ].map((f) => "deploy/pve/" + f),
  "tests/pve_linux.py",
];

export const pveDocs = [
  "docs/pve.md",
  "docs/pve.zh-CN.md",
  "docs/images/pve-call.png",
];

export const gatewayFiles = [
  "deploy/physical/controller.conf",
  ...[
    "10-bridge.netdev",
    "10-bridge.network",
    "10-p1.network",
    "10-p2.network",
    "bridge.json",
  ].map((f) => "deploy/physical/bridge/" + f),
  "deploy/physical/lk-lab-gateway.service",
  "internal/physmetrics/openwrt/lk_wifi_retries.lua",
  ...["dnsmasq.conf", "forwarding.conf", "qa.nft", "timesyncd.conf"].map(
    (file) => "deploy/physical/example/" + file,
  ),
  ...[
    "10-trunk.network",
    "10-uplink.network",
    ...["110", "120", "150"].flatMap((v) => [
      "10-qa" + v + ".netdev",
      "20-qa" + v + ".network",
    ]),
  ].map((file) => "deploy/physical/example/networkd/" + file),
];

export function copyAssets(stage, files = gatewayFiles) {
  for (const file of files) {
    const path = join(stage, file);
    mkdirSync(dirname(path), { recursive: true });
    copyFileSync(file, path);
  }
}
