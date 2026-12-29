# LiveKit Network Lab

[Home](../README.md) · [PVE virtual network](pve.md) · [Physical Wi-Fi lab](physical.md) · [简体中文](guide.zh-CN.md) · [Network design (Chinese)](architecture.zh-CN.md) · [Multi-room validation (Chinese)](capacity-check.zh-CN.md)

Use the [QA portal](qa.md) for real testers, larger rooms, background publishers and Linux kernel experiments. This guide covers the standalone browser runner.

See [Regression cases](cases.md) to replay an aligned capture, pin a threshold and compare builds.

## Language

The first visit opens in English. Choose **简体中文** or **English** in the header. A language change keeps edits, the current timeline position and active experiments intact. User-defined scenario names, IDs and raw logs stay as supplied. The lab and Observer share the browser preference when both use the same origin. Use `/lab/?lang=zh-CN` or `/lab/?lang=en` for a link with an explicit language. For a standalone lab use `/?lang=zh-CN` or `/?lang=en`.

## Build

Use Go 1.26.12, Node.js 22, a local LiveKit server executable, the adjacent `lk-media-observer` checkout and a browser with headless WebRTC support. The verified layout has `lk-network-lab`, `lk-media-observer`, `client-sdk-js` and `others/livekit-server` in the same workspace. The lab reuses the observer's installed esbuild and SDK. No npm install is needed inside the lab. On Windows the runner assigns each test process to a private job object so the child processes exit if the runner fails. On Linux it uses a process group and a parent death signal.

```sh
cd ../lk-media-observer
npm ci
npm run sdk
# Skip this step if the instrumented binary is already available.
go run ./cmd/sfu-build -src ../others/livekit-server -out bin/livekit-observed
cd ../lk-network-lab
node scripts/build-session.mjs
go build -o bin/lab ./cmd/lab
bin/lab serve
```

Open [the loopback console](http://127.0.0.1:18791/). The default browser is Firefox. On Windows use `bin/lab.exe serve -sfu ../lk-media-observer/bin/livekit-observed.exe -browser "C:\Program Files\Google\Chrome\Application\chrome.exe"`. The browser uses an isolated temporary profile, a synthetic 640 × 360 VP8 canvas and muted video. It opens no microphones or cameras. A stock compatible SFU can carry media, but recording SFU retransmission counters requires the observer build.

Set `OBSERVER_SRC` to use a different observer source directory. `LIVEKIT_JS` selects an ESM bundle. The default is `../client-sdk-js/dist/livekit-client.esm.mjs` with the observer's installed npm package as fallback. To compare builds, supply an alternate bundled session, SFU executable or both when starting the service.

```sh
LIVEKIT_JS=../lk-media-observer/node_modules/livekit-client/dist/livekit-client.esm.mjs \
  node scripts/build-session.mjs dist/session-npm.js
bin/lab serve -build local -candidate-session dist/session-npm.js -candidate-name npm
```

The service rejects byte-identical pairs. It hashes the SFU and session files at startup. Restart it after replacing either file. Two builds may have the same public SDK version. Keep the browser and machine load comparable.

## First experiment

1. Run **Baseline** for a baseline. A fresh process creates one test room per run. The clock starts after the receivers have seen video and every peer has used its TURN relay in both directions.
2. Open **Shared branch bottleneck**. Two subscribers share `branch`. The control subscriber has an independent path. Drag the time slider. Select a participant to inspect the active path or a link to edit the effective stage.
3. Add changes in **Fault timeline**. A link change can replace upstream and downstream profiles independently and cut or restore signaling. A client change can assign a new ordered path or rebind its UDP source port. Forced SDK reconnects are explicitly labeled.
4. Set **Runs** to 1–20. If configured, **A/B builds** alternates the two builds once per repetition. One batch runs at a time. Stopping a batch keeps earlier completed reports.
5. Use **Run report** to inspect changes, actual event timing, frames, NACK, PLI, SFU RTX bytes and link counters. **Reload original scenario** copies the original conditions. **Fit observations** builds a new hypothesis from one test client's measurements. Compare only equal scenario fingerprints.

## Manage scenarios

Use **New scenario** to start with two clients, clean links and an empty timeline. Set the name, duration and seed. **Duplicate** creates an independent copy of the current plan, including any changes in the editor. The eight presets stay available as templates. Select **Save scenario** to keep an imported plan, a report snapshot or an edited preset. Edits to a saved scenario are persisted when you confirm them in the editor. Use **Scenario settings** to rename it.

The **My scenarios** list is shared by authorized operators of this service. Bookmark the `#scenario-…` URL or reopen it from the list. When another operator saves first, the editor keeps your changes in a draft. Copy the draft to preserve both versions. **Delete scenario** asks for confirmation, removes only the selected saved scenario and keeps its previous experiment reports.

For the burst loss preset, the initial preview is at 4 s. Select `viewer` to inspect each direction and jump to the stage that supplies it. Select `wifi` to edit the 65 ms delay, 12 ms jitter, 3% loss and two-packet bursts. The stage selector also offers the initial conditions, the 10 s bandwidth reduction and the explicit recovery at 17 s. Changes to a shared link apply to every client using it.

## Replay from the observer

Enable `recorder` for selected clients using observer SDK 1.3.0 or later. Put the following inside the existing `observeRoom` options. Keep offline persistence enabled to protect triggered samples during connectivity failures.

```ts
recorder: { intervalMs: 500, beforeMs: 60000, afterMs: 30000, maxTracks: 2 },
offline: { namespace: stableOpaqueAccountId },
```

Capture manually with `watcher.capture()`. React Native applications should pass their storage adapter and report the actual network type with `watcher.context("network", "wifi")`, `"cellular"` or `"none"` on changes. The runner uses browser clients. It does not reproduce a native app's background policy, device hardware or radio.

In the observer, select a participant in the room, choose an incident and window, then use **Export trace** for a portable trace or **Retest in lab** for a same-origin transfer. The lab waits for you to start the experiment. The export contains relative times, numeric measurements and selected event names. Keep all exports private. For a self-contained demo, import [the sample trace](../examples/network-trace.json), enable the path-switch option and refit.

Run these commands from the repository root to convert saved data, execute a test and compare trials.

```sh
bin/lab derive -in examples/network-trace.json -handoffs -out state-plan.json
bin/lab run -plan state-plan.json -check -out first.json
bin/lab run -plan state-plan.json -check -out second.json
bin/lab compare first.json second.json
bin/lab derive -in first.json -peer viewer -out refit.json

bin/lab derive -logs -room RM_test -peer PA_test \
  -from 1700000000000 -to 1700000020000 -out incident.json \
  examples/observer.jsonl examples/livekit.jsonl
```

Use exact room and participant SIDs and a half-open Unix millisecond window. Input is one JSON object per line. The converter follows client SID changes within the same join, deduplicates observation IDs and maps recognized LiveKit log messages. `ts` may be Unix seconds, milliseconds or an RFC 3339 string. Combine `-in` and `-logs` only for the same window. Only log and webhook markers are added to the capture. Raw JSONL stays on the CLI machine. A bare log line about a reconnect provides no measurements. Pair it with observations or choose the explicit interruption estimate if the log has both endpoints.

`-check` returns a nonzero result for missing receiver stats or final media, an unfinished reconnect or truncated telemetry. `-max-gap-ms 3000` adds a receiver gap threshold. The JSON report is written before checks run. Choose criteria appropriate to the intentional outage.

## What the replay means

- A capture spans at most 300 seconds and 12,000 records. Partial exports are rejected. The fitter pads up to 2.5 seconds before and 7 seconds after the trace, with a minimum total duration of 12 seconds and a hard maximum of 300 seconds.
- Each direction uses overlapping interval deltas. Within each bin, high-frequency client samples take priority over normal client samples and then SFU samples. The default bin width is 1 second, reduced to 500 or 250 ms for suitable captures. `-step-ms` accepts 250, 500, 1000, 2000 and 5000. A finer grid cannot restore missing observations. Unobserved bins have no additional impairment.
- Round-trip time is split equally across directions. Receiver jitter approximates the spread of random per-packet delay. Measured loss is an endpoint estimate after transport feedback and recovery. `-estimate-rate` uses the selected candidate pair's bandwidth estimate when available. Received bitrate alone cannot identify link capacity.
- Explicit offline intervals block both media directions and signaling. An unpaired offline event lasts through the capture end. `-estimate-interruptions` tries the first half of a paired reconnect interval outside explicit outages. A signaling-only attempt blocks signaling alone. `-handoffs` models explicit changes between Wi-Fi and cellular as new paths and UDP rebinding. These options are off by default. No measured reconnect success is forced into a trial.
- Use the smallest clock uncertainty as a diagnostic. Timestamps retain their original relative positions. Clock skew, upload gaps, queue behavior, retransmissions, browser scheduling and codec adaptation limit fidelity. No customer media, packet payloads, SDP or logged credentials are replayed.

[Scenario format, HTTP routes, deployment and validation](operations.md)
