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
