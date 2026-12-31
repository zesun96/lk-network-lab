# Replay an inter-region link with lk-mesh

[中文](mesh-trace.zh-CN.md) · [Scenario editor](guide.md) · [Sample](../examples/mesh-interconnect.json)

Use this export to test whether one network path can carry a call while the other deteriorates. Each attendee keeps one native LiveKit session. The redundant links run between the SFUs. Losing the attendee's own Internet access or their SFU is a different test.

1. In the scenario editor open **Burst loss and recovery**, import a scenario, or fit one from an Observer case. For a longer drill import `examples/mesh-interconnect.json`.
2. Choose **Cluster trace**. Select `wifi` as the first path. Leave the second clean for a control or select `backup` in the longer example. The summary counts changes that affect the selected media links.
3. Download `mesh-trace.json`. To reproduce the same export offline use one of the commands below. Keep the source scenario with the test report so the mapping and the suspected cause can be reviewed.
4. On an isolated Linux test host, set `MESH_TRACE` to the absolute file path **before** building the integration bundle in the `lk-mesh` repository. Follow `lk-mesh/docs/interconnect.md` to install and run `cluster-wan`. The download and CLI do not contact live network equipment.

```sh
go run ./cmd/lab mesh-trace -preset 0 -primary wifi -out burst.json
go run ./cmd/lab mesh-trace -plan examples/mesh-interconnect.json -primary wifi -backup backup -out mesh-trace.json
```

## How links map to the test

| Scenario data | Cluster replay |
| --- | --- |
| First and second selected links | Separate QUIC fabrics 1 and 2. Omitting the second leaves it healthy. |
| Downlink / uplink | East to West / West to East, including QUIC feedback over that connection. |
| Initial profiles, timed replacements | Milliseconds from the start of measurement after all subscriptions are ready. A supplied `{}` clears one direction. |
| Delay, jitter, burst loss, duplication, reordering, bandwidth, queue and offline | Linux NetEm and TBF on the isolated ports. The burst setting is a target mean run length. |
| Client handoffs, signal changes, SDK actions, other links, labels, references, IDs | Excluded. Packet delivery slots on the selected links are rejected. |

The file carries only numbers, Booleans and fixed field names. `POST /api/mesh-trace` accepts `scenario`, `primary` and optional `backup` using the same origin and `X-Lab: 1` requirements as validation. It returns a version 1 trace with `durationMs`, `seed`, two `paths` and a `timeline`. Each change specifies `atMs`, `path` (1 or 2) and one or both directions.

The longer sample starts with the same 4, 10 and 17 second downlink changes as the burst preset. It adds latency to the backup, blocks the first link in both directions from 24 to 39 seconds and blocks only the backup downlink from 55 to 69 seconds. Compare queue counters with received packets and decoded frames. A trace fitted to a last-mile problem lets you test a similar impairment between servers. It cannot establish which link failed in the original call or reproduce its exact packets.

## Check protected browser playback

Import the [42-second scenario](../examples/mesh-reserve.json) and select `wifi` and `backup` for export. Both links belong to the primary interconnect A. The independent reserve B stays outside the trace. The scenario limits bandwidth at 3 seconds and cuts the first link at 8 seconds. Both links are blocked from 12 to 24 seconds, then recover in stages.

With the repositories side by side, prepare Chrome and the SDK as described in `lk-mesh/docs/cluster-validation.md`. Run these commands from the Lab root.

```sh
go run ./cmd/lab mesh-trace -plan examples/mesh-reserve.json -primary wifi -backup backup -out mesh-reserve-trace.json
cd ../lk-mesh
python -B tests/integration/browser_check.py --trace ../lk-network-lab/mesh-reserve-trace.json --out reserve-run
```

Open `lk-mesh/reserve-run/index.html` and choose **First reserve use**. Check audio and video for both viewers during the cut and confirm both paths return to service. Keep `cluster-replay.jsonl` with the exported trace and use a fresh output directory for each run. The loopback test shapes only the selected QUIC datagrams and requires no system traffic control permissions.
