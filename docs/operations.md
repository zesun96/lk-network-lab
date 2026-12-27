# Scenario format and operations

[Guide](guide.md) · [中文](guide.zh-CN.md)

This guide covers the loopback browser runner. See [QA operations](qa.md) for LAN testers, load jobs and the optional kernel executor.

## Scenario version 1

Export the first preset with `bin/lab presets -preset 0 -out loss.json`. `bin/lab validate -plan loss.json` validates it and prints its comparison fingerprint. To list every preset, omit `-preset`. Use `-` for JSON on standard input and output where applicable.

```json
{
  "version": 1,
  "name": "Shared link",
  "durationMs": 24000,
  "seed": 42,
  "peers": [
    {"id": "sender", "role": "publisher", "path": ["studio"]},
    {"id": "viewer", "role": "subscriber", "path": ["wifi", "edge"]},
    {"id": "guest", "role": "subscriber", "path": ["edge"]}
  ],
  "links": [
    {"id": "studio", "up": {}, "down": {}},
    {"id": "wifi", "up": {}, "down": {"delayMs": 20}},
    {"id": "edge", "up": {}, "down": {}}
  ],
  "timeline": [
    {"atMs": 3000, "link": "edge", "down": {"kbps": 500, "queueMs": 200}},
    {"atMs": 7000, "link": "wifi", "signalBlocked": true},
    {"atMs": 9500, "link": "wifi", "signalBlocked": false},
    {"atMs": 12000, "link": "edge", "down": {}},
    {"atMs": 14000, "peer": "viewer", "path": ["edge"], "rebind": true}
  ]
}
```

- Use unique IDs with 1–32 lowercase ASCII letters, digits, underscores or hyphens, starting with a letter. A plan has 2–8 clients and up to 24 links. At most three participants publish. A `duplex` participant sends and subscribes, so another publisher must be present. Each ordered upstream path has one to eight distinct links. The downstream path reverses the order. Peers using the same link share its directional queue.
- Set `durationMs` between 3,000 and 300,000, a nonnegative JavaScript-safe integer `seed` and up to 800 time-ordered changes. An update replaces an entire supplied direction. Omit a direction to preserve it or supply `{}` to clear it. The signaling switch is independent. Changes apply from the start of the measurement period.
- A peer update can change `path`, request UDP rebinding or use `action` with `signal-reconnect` or `full-reconnect`. The latter two are explicit SDK controls. An action's listed execution time is when the runner queued it. The browser polls about every 200 ms. Check SDK events for actual behavior.
- The optional `reference` contains measured summaries and selected timing markers. It does not control the SDK. The comparison fingerprint excludes `reference` and the display name and includes the seed, path configuration and timeline.

| Profile field | Range | Interpretation |
| --- | --- | --- |
| `delayMs` | 0–3,000 | One-way delay |
| `jitterMs` | 0–1,000 | Gaussian standard deviation. Negative total delay is clamped to zero. |
| `lossPct`, `burstPackets` | 0–100%, 0–200 | Long-run target loss with fixed-size bursts. Zero and one select individual packets. |
| `kbps`, `queueMs` | 0–1,000,000 kbps, 0–3,000 ms | Shared packet serialization and tail drop. Rate zero disables the limiter. A zero queue setting selects 250 ms when limited. |
| `reorderPct` | 0–100% | Hold selected packets longer to encourage reordering. The counter measures selections. |
| `duplicatePct` | 0–50% | Enqueue one extra copy 1 ms later. |
| `blocked` | Boolean | Cut the selected direction and invalidate queued packets for affected paths. |

## HTTP and storage

The trusted observer forwards `/lab/` to the management service. All routes below are relative to that prefix. POST requests require JSON, `X-Lab: 1` and the same origin when an Origin header is present. The body limit is 8 MiB. Paths and browser binaries are operator settings, absent from scenario input.

| Method and path | Purpose |
| --- | --- |
| GET `api/catalog` | Presets, the `blank` starter plan and build labels with revision hashes |
| GET `api/scenarios` | Saved scenario IDs, names, revisions, update times and durations, most recently updated first |
| GET `api/scenarios/{id}` | Get the saved record with its `scenario` and `revision` |
| POST `api/scenarios` | Create a new record from `{"scenario": …}`. To copy, supply the current plan with a distinct name. |
| POST `api/scenarios/{id}` | Replace a saved plan with `{"revision": "…", "scenario": …}` |
| POST `api/scenarios/{id}/delete` | Delete that revision using `{"revision": "…"}` |
| GET `api/status` | Current or last job and persisted recent summaries |
| GET `api/active/{jobID}` | Running scenario |
| POST `api/validate` | Validate and normalize a plan |
| POST `api/derive` | Accept `{"trace": …, "options": {"stepMs": 0, "handoffs": false, "estimateRate": false, "estimateInterruptions": false}}` |
| POST `api/run` | Start `{"scenario": …, "repeat": 1, "compare": false}`. A concurrent job returns 409. |
| POST `api/cancel` | Stop the active job with `{"id": "…" }` |
| GET `api/runs/{id}` | Complete saved report |
| GET `api/runs/{id}/trace/{peer}` | Reconstruct the selected test endpoint's observed trace |
| POST `api/compare` | Select reports with `{"ids": ["…", "…"]}` |

Saved plans use the `scenarios/` subdirectory of `-state`, by default `state/runs/scenarios/`. The server creates IDs and revisions and validates plans before writing them. A duplicate name or stale revision returns 409. A deleted or unknown ID returns 404. Keep only one running lab service per state directory. All authorized operators of that service share the same library. The limit is 256 scenarios, 8 MiB per stored record and 256 MiB total. Reaching capacity rejects the write and preserves existing plans. Deleting a scenario leaves historical reports intact. A copied plan keeps the same comparison fingerprint until conditions change.

A private directory at `state/runs` holds completed reports across restarts, bounded to the newest 60 or 256 MiB. Use a dedicated directory. Atomic file replacement protects completed runs. Interrupted runs are discarded. A run keeps at most 100,000 telemetry rows. Truncation is flagged and disables refitting. Review any names you type before sharing an export.

The Go scheduler also accepts [Mahimahi-style delivery timestamps](https://manpages.debian.org/testing/mahimahi/mm-link.1.en.html). One integer millisecond per line grants 1,500 bytes. Equal timestamps are valid. Unused past capacity expires. A packet spanning slots departs at the last required slot. Use `opportunities: {timesMs: [2, 6, 6, 10], periodMs: 10}` instead of a fixed `kbps` value on that direction. Period zero plays once. Queuing beyond the budget increments `overflow`, and exhausting a finite trace increments `exhausted`. Across the scenario up to 240,000 slots are accepted. The Linux kernel backend rejects this queue type.

```sh
bin/lab slots -up examples/uplink.trace -down examples/downlink.trace -period-ms 1000 -out slots.json
bin/lab validate -plan slots.json
bin/lab run -plan slots.json
```

The headless browser uses a local authenticated [Pion TURN](https://github.com/pion/turn) relay. Both endpoints of the relay path are on IPv4 loopback. Each allocation can communicate only with the temporary SFU's UDP port. Delays are scheduled per hop. Loss, queue overflow and partition counters count modeled drops. Signaling is a separate TCP proxy with a hard disconnect switch. This is a virtual path inside the lab. It does not require network namespaces, root access or host firewall changes.

Frame counts combine all received videos per test participant. The longest gap includes the unfinished interval at the end. The browser reports video callbacks when available, with a decoded-frame fallback sampled around every 200 ms. Final media requires a connected receiver with a recent frame within one second. A short interruption of one track can be hidden by another active track. NACK and PLI come from normal client samples. Downstream RTX comes from SFU reports timestamped inside the measurement window and may miss a partial final batch. An RTX value of zero with no SFU measurements is inconclusive. Percentiles use the nearest rank of each run's worst event. A run with no recovered reconnect contributes no recovery latency.

## Deploy beside the observer

The user installer assumes an existing Linux deployment at `~/lk-media-observer`, an instrumented server in its `bin` directory, Firefox on PATH, a trusted console IPv4 and a working user systemd manager. On a build host, produce Linux amd64 binaries at `bin/lab` and `../lk-media-observer/bin/observer`, build the observer web console and SDK package, then run the following.

```sh
node scripts/package.mjs --observer --candidate
```

Omit `--candidate` if no distinct alternate session bundle exists. Omit `--observer` if the installed collector already supports `OBSERVER_LAB` and `/api/replay`. Transfer the resulting archive to the Linux user's home directory and extract it into a **separate** staging directory.

```sh
mkdir -p ~/lab-stage
tar -xzf ~/lk-network-lab-linux-amd64-observer.tgz -C ~/lab-stage
bash ~/lab-stage/deploy/install-user.sh
systemctl --user is-active lkn-lab lko-collector
curl -fsS http://127.0.0.1:18791/api/status
```

The script preserves previous artifacts under `~/lk-network-lab/backups`, enables `lkn-lab` and sets `OBSERVER_LAB=http://127.0.0.1:18791` in a user drop-in for `lko-collector`. It restarts both services and checks readiness. This installer exposes the lab through the existing observer. A separately installed QA portal can also proxy this lab for authenticated operators. The trusted workstation uses `http://SERVER:8790/lab/`. The loopback listener assumes a trusted local OS account. IP-based access control and plain HTTP require a private network. Use authenticated TLS access on untrusted networks.

For a Windows archive, build both executables with `.exe` extensions and pass `--windows`. Start the console manually as described in the guide. The Linux installer is only for Linux.

## Verification

```sh
go test ./...
go vet ./...
go test -race ./...
LAB_URL=http://127.0.0.1:18791/ node tests/browser.cjs
LAB_URL=http://127.0.0.1:18791/ node tests/matrix.cjs
LAB_URL=http://127.0.0.1:18791/ node tests/matrix.cjs 8
LAB_URL=http://127.0.0.1:18791/ LAB_EXERCISE=1 LAB_REPEAT=3 node tests/refit.cjs
OBSERVER_URL=http://SERVER:8790 node tests/observer.cjs
```

The browser checks use Playwright from the sibling JS SDK and installed Chrome. Without `LAB_URL`, the editor test starts a local Windows build with both session bundles. `LAB_EXERCISE=1` enables live runs, cancellation and report checks in the UI tests. The matrix always launches experiments. Run it only on a dedicated lab. Optional case 8 uses the sample bidirectional capture. Case 9 runs three senders and five receivers and partitions two of the receivers. The refit test expects a completed burst-loss preset. The observer test uses isolated demo data unless `OBSERVER_TEST_END` is set to a matching browser integration test window.
