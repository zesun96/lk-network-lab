// Fit a new experiment from measured RTC counters without copying link settings.
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const assert = require("node:assert/strict");
const url = process.env.LAB_URL || "http://127.0.0.1:18791/";
async function main() {
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 980 },
    });
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    const { history, job } = await (
      await page.request.get(url + "api/status")
    ).json();
    assert.ok(!job.active);
    const first = history.find(
      (h) => h.name === "Burst loss and recovery" && h.dropped > 0,
    );
    assert.ok(first, "run preset 0 first");
    await page.goto(url + "#run-" + first.id);
    await page.locator("#observed").waitFor();
    await page.locator("#observed-peer").selectOption("viewer");
    const next = page.waitForResponse((r) => r.url().endsWith("/api/derive"));
    await page.click("#observed");
    const derived = await next;
    assert.equal(derived.status(), 200);
    const p = await derived.json();
    assert.ok(p.reference.highRate > 0);
    assert.ok(p.timeline.length > 0);
    assert.ok(p.timeline.every((c) => !c.action && !c.down?.kbps));
    await page.locator("#capture .reference").waitFor();
    console.log(
      "Measured",
      first.id,
      "steps",
      p.timeline.length,
      "high-rate",
      p.reference.highRate,
      "gap in coverage",
      p.reference.missingMs,
      "peak loss",
      p.reference.peakLoss,
      "peak RTT",
      p.reference.peakRtt,
    );
    if (process.env.LAB_EXERCISE === "1") {
      const repeats = Number(process.env.LAB_REPEAT || 1);
      await page.fill("#repeat", String(repeats));
      await page.click("#run");
      await page.locator("#stop").waitFor();
      await page
        .locator("#stop")
        .waitFor({
          state: "hidden",
          timeout: (p.durationMs + 70000) * repeats,
        });
      const { job } = await (await page.request.get(url + "api/status")).json();
      assert.equal(job.phase, "complete", job.error);
      assert.equal(job.runs.length, repeats);
      if (repeats > 1) {
        await page.locator("#groups table").waitFor();
        const groups = await (
          await page.request.post(url + "api/compare", {
            data: { ids: job.runs },
            headers: { "X-Lab": "1" },
          })
        ).json();
        console.log(
          "Repetitions",
          JSON.stringify(groups.find((g) => g.peer === "viewer")),
        );
        await page.click("#tab-report");
      }
      await page.locator("#report .reference").waitFor();
      const id = await page.evaluate(() => location.hash.slice(5));
      assert.notEqual(first.id, id);
      const r = await (await page.request.get(url + "api/runs/" + id)).json();
      assert.ok(r.applied.length === p.timeline.length);
      console.log(
        "Refit",
        JSON.stringify({
          id,
          originalGap: first.quality.viewer.maxFrameGapMs,
          retestedGap: r.quality.viewer.maxFrameGapMs,
          originalDrops: first.dropped,
          drops: r.dropped,
          flowing: r.quality.viewer.flowingAtEnd,
        }),
      );
    }
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}
main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
