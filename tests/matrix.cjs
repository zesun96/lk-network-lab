// Opt-in end-to-end checks. Only synthetic scenarios can be sent to the lab.
const assert = require("node:assert/strict");
const { setTimeout: delay } = require("node:timers/promises");
const url = process.env.LAB_URL || "http://127.0.0.1:18791/";
async function api(path, body) {
  const res = await fetch(
    new URL("api/" + path, url),
    body
      ? {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Lab": "1" },
          body: JSON.stringify(body),
        }
      : {},
  );
  const data = await res.json();
  if (!res.ok) throw Error(data.error || res.statusText);
  return data;
}
async function test(plan, number) {
  let job = await api("run", { scenario: plan, repeat: 1, compare: false });
  const id = job.id;
  const expires = Date.now() + plan.durationMs + 80000;
  while (job.active) {
    if (Date.now() > expires) {
      await api("cancel", { id });
      throw Error("timed out: " + plan.name);
    }
    await delay(1200);
    job = (await api("status")).job;
    assert.equal(job.id, id, "job changed");
  }
  assert.equal(job.phase, "complete", job.error);
  const r = await api("runs/" + job.runs[0]);
  const q = r.quality.viewer;
  assert.equal(r.applied.length, plan.timeline.length);
  assert.ok(q.frames > 0 && q.samples > 0);
  assert.ok(
    r.rows.some(
      (row) => row.origin === "client" && row.kind === "networkTrace",
    ),
  );
  assert.doesNotMatch(
    JSON.stringify(r),
    /eyJhbGci|v=0\\r|candidate:|Bearer |network-lab-private|password|credential|127\.0\.0\.1:/,
  );
  console.log(
    JSON.stringify({
      number,
      id: r.id,
      scenario: plan.name,
      changes: r.applied.length,
      dropped: r.dropped,
      maxGap: q.maxFrameGapMs,
      control: r.quality.control?.maxFrameGapMs,
      nacks: q.nacks,
      rtx: q.rtx,
      reconnects: q.reconnects,
      recovered: q.recovered,
      recovery: q.recoveryMs,
      flowing: q.flowingAtEnd,
    }),
  );
  if (number === 0) {
    assert.ok(r.dropped > 0);
    assert.ok(q.nacks > 0);
  }
  if (number === 1) {
    assert.equal(r.dropped, 0);
    assert.ok(q.flowingAtEnd);
  }
  if (number === 2) {
    assert.ok(q.maxFrameGapMs >= 4000);
    assert.equal(q.reconnects, 0);
  }
  if (number === 3) {
    assert.ok(q.reconnects > 0 && q.recovered > 0);
    assert.equal(r.dropped, 0);
  }
  if (number === 4) {
    assert.ok(q.maxFrameGapMs >= 7500);
    assert.ok(q.reconnects > 0 && q.recovered > 0);
  }
  if (number === 5) {
    assert.ok(
      q.maxFrameGapMs > r.quality.control.maxFrameGapMs &&
        r.quality.colleague.maxFrameGapMs > r.quality.control.maxFrameGapMs,
    );
    assert.ok(r.quality.control.flowingAtEnd);
  }
  if (number === 6) assert.ok(r.applied.some((c) => c.rebound > 0));
  if (number === 7) assert.ok(q.reconnects > 0);
  if (number === 9) {
    const peers = plan.peers.map((p) => ({ ...p, ...r.quality[p.id] }));
    console.log(
      "Eight participant check",
      peers.map((p) => [p.id, p.frames, p.maxFrameGapMs, p.samples]),
    );
    assert.equal(peers.length, 8);
    assert.ok(peers.every((p) => p.samples > 0));
    assert.ok(
      peers
        .filter((p) => p.role === "subscriber")
        .every((p) => p.frames > 0 && p.flowingAtEnd),
    );
    assert.ok(r.quality.guest.maxFrameGapMs >= 2800 && q.maxFrameGapMs >= 2800);
    assert.ok(r.quality.control.maxFrameGapMs < q.maxFrameGapMs);
  }
  if (number === 8) {
    assert.ok(r.quality.sender.frames > 0 && r.quality.viewer.frames > 0);
    assert.ok(r.applied.some((c) => c.rebound > 0));
    assert.equal(r.scenario.reference.handoffs, 1);
    assert.equal(r.scenario.reference.explicitOutages, 1);
  }
}
async function main() {
  const { presets } = await api("catalog");
  const selected = process.argv.slice(2).map(Number);
  for (const i of selected.length ? selected : [0, 1, 2, 3, 4, 5, 6, 7]) {
    if (i === 9) {
      const p = structuredClone(presets[1]);
      p.name = "Eight clients, two isolated";
      p.durationMs = 19000;
      p.links.push({ id: "wired", up: {}, down: {} });
      for (const id of ["speaker2", "speaker3"])
        p.peers.push({ id, role: "publisher", path: ["studio"] });
      for (const id of ["guest", "control", "east", "west"])
        p.peers.push({
          id,
          role: "subscriber",
          path: [id === "guest" ? "wifi" : "wired"],
        });
      p.timeline = [
        { atMs: 5000, link: "wifi", down: { blocked: true } },
        { atMs: 8000, link: "wifi", down: {} },
      ];
      await test(p, i);
      continue;
    }
    if (i === 8) {
      const plan = await api("derive", {
        trace: require("../examples/network-trace.json"),
        options: { handoffs: true, estimateRate: true },
      });
      assert.equal(plan.reference.stepMs, 500);
      await test(plan, i);
      continue;
    }
    assert.ok(presets[i]);
    await test(presets[i], i);
  }
}
main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
