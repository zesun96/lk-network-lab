# Regression cases

[Guide](guide.md) · [简体中文](cases.zh-CN.md)

A case pins a scenario, a receiver and one threshold. Saving it leaves the network untouched. A run uses an isolated room and synthetic video.

## Recheck a freeze

1. Select the affected receiver and time range in Observer. Optionally choose one or two other participants in that room. Open the capture in the lab, import the exported file, or configure known conditions in the editor.
2. Inspect the timeline, missing samples and assumptions. A group maps to duplex peers `u1` through `u3` in selection order. Reference statistics describe the first peer. Paths are independent by default. Set a shared cap only if a common bottleneck is plausible. Each direction has its own queue.
3. Open **Regression cases**. Pick the receiver and **Max frame gap (ms)**, set **At least** to 2000 and choose **Save as case**. Avoid personal data in names. To change a case, load it in the editor and save another snapshot.
4. Run a clean control and the impaired case. Choose 1–20 repeats per build. When two builds are installed, select **A/B builds** to run both in sequence each round. Check the build label, revision, SDK and browser before comparing groups.
5. Use **View report** to inspect changes, received frames and reconnects. Bookmark `#case-<id>` or export the case. Reports retain a `caseId`. Opening the cases tab from a linked report selects the case if it still exists.

## Interpret the outcome

A complete recording at or above the threshold counts as reproduced. Metrics include maximum frame gap, reconnect count, maximum recovery time, stopped video at the end, NACK count and peak RTT. A negative result requires flowing video and completed recovery. One negative result is insufficient to claim a fix.

Incomplete evidence includes a mismatched build or scenario, a partial recording, missing measurements, or changes applied over 100 ms early or over 1 s late. Execution failures, interrupted runs and cancellations are tracked separately.

An aligned export covers 2–3 peers, up to 300 seconds and 12,000 total rows. Capture timestamps retain device clock uncertainty. Review active subscriptions and network paths manually. This runner cannot infer the exact radio conditions, packets or room topology from aggregate statistics.

## Align device clocks

The default fit keeps the recorded times. With client 1.7.0 or later, set `reportClockSync: true` when installing the Observer watcher. The paired LAN test pages already enable it. Include a margin before and after the incident. Select **Align client clocks to the collector** and **Refit**. Check the adjustment, uncertainty and number of measurements for each peer in **Trace details**. Corrections survive saving a case. Exporting the original trace still returns the unmodified measurements.

Each participant needs at least two independent `clockSync` replies at least one second apart. Each useful reply has uncertainty of 1–125 ms. Ignore slower replies. Estimates repeated on several media tracks cannot substitute for these replies. The outer observations must be within 30 seconds of the client's first and last events. Gaps between accepted measurements cannot exceed 60 seconds.

Lab intersects the estimated offset ranges with a 5 ms allowance for rounding and short-term clock drift. The midpoint is added to client timestamps only. Offsets beyond ±10 seconds, disjoint ranges and corrections that move events outside the capture fail the fit. Narrow an unstable interval or expand the edges of a clipped export. Keep the original fit when evidence is insufficient. SFU hosts still need synchronized clocks. Events closer than the combined uncertainties may be in either order.

On the CLI add `-align-clocks` to `lab derive -in ...` for a single or grouped Observer capture. The JSON option for `POST /api/derive` and `POST /api/derive-group` is `options.alignClocks`. The scenario stores `reference.alignment` in selection order. Raw log merging cannot be combined with this option.

## Offline and HTTP use

```sh
lab derive -in network-traces.json -shared-kbps 2048 -out plan.json
lab validate -plan plan.json
```

Omit the cap for independent paths. The group already defines its window and peers. Single-peer log options cannot be combined with it.

Paths below are relative to the lab. Add `/lab` behind Observer and use the operator's existing authorization. Send JSON for POST requests.

| Request | Body or response |
| --- | --- |
| POST `/api/derive-group` | `{trace, options, sharedKbps}`. Set 0 or 128–50,000 kbps |
| POST `/api/cases` | `{title, focus, metric, threshold, scenario}`. Returns an ID and scenario fingerprint |
| GET `/api/cases` and `/api/cases/{id}` | Index, snapshot, attempts and grouped outcomes |
| POST `/api/cases/{id}/run` | `{fingerprint, repeat, compare}`. Returns a job. Conflicts reject a stale fingerprint or busy runner |
| POST `/api/cases/{id}/delete` | `{fingerprint}`. Removes the case and verdicts. Run reports remain |

The `cases` directory under `-state` holds up to 128 cases of 2 MiB each, with the latest 200 attempts per case. Separate full reports rotate at 60 reports or 256 MiB. Verdicts retain the report ID after rotation.
