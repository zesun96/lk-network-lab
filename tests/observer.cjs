const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const assert = require("node:assert/strict");
const url = process.env.OBSERVER_URL || "http://127.0.0.1:8790";
const end = process.env.OBSERVER_TEST_END;
async function main() {
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 980 },
      timezoneId: "Asia/Shanghai",
    });
    page.setDefaultTimeout(12000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    await page.goto(
      url +
        (end
          ? "/?end=" + encodeURIComponent(end) + "&view=rtcstats"
          : "/#demo"),
    );
    const language = page.locator("select.language");
    assert.equal(await language.inputValue(), "en");
    await language.selectOption("zh-CN");
    await page.getByText("网络实验室 ↗").waitFor();
    if (end)
      await page
        .locator("h1")
        .filter({ hasText: "observer-browser" })
        .waitFor();
    await page.getByText("事件时间线", { exact: true }).click();
    await page
      .getByPlaceholder(/事件 .*joinId/)
      .fill(end ? "rtcstats.close" : "join-demo");
    await page.locator("tbody td:nth-child(4) button").first().click();
    await page.getByLabel("选择故障时间").waitFor();
    if (!end) await page.getByLabel("选择故障时间").selectOption({ index: 2 });
    if (end) await page.getByLabel("现场时长").selectOption("15");
    const capture = page.waitForResponse((resp) =>
      resp.url().includes("/api/replay?"),
    );
    await page.getByText("导出网络现场", { exact: true }).click();
    const response = await capture;
    if (!response.ok()) throw Error("trace export HTTP " + response.status());
    const trace = await response.json();
    assert.equal(trace.format, "lk-trace-v1");
    if (end) assert.ok(trace.durationMs <= 15000);
    assert.ok(trace.rows.some((x) => x.kind === "sample"));
    assert.doesNotMatch(
      JSON.stringify(trace),
      /joinId|room|peer|PA_|RM_|join-demo|token|candidate:|127\.0\.0\.1|Bearer/,
    );
    const transfer = page.waitForResponse((res) =>
      res.url().includes("/lab/api/derive"),
    );
    await page.getByText("在实验室重测 ↗", { exact: true }).click();
    const derived = await transfer;
    assert.equal(derived.status(), 200);
    const plan = await derived.json();
    assert.ok(plan.reference.points > 0);
    assert.equal(plan.reference.inferred, 0);
    assert.ok(plan.timeline.every((c) => !c.action));
    await page.getByText("现场网络回放", { exact: true }).first().waitFor();
    await page.locator("#capture .reference").waitFor();
    const labLanguage = page.locator("#language");
    assert.equal(await labLanguage.inputValue(), "zh-CN");
    const snapshot = await page.inputValue("#seek");
    await labLanguage.selectOption("en");
    await page.getByText("Observed network", { exact: true }).first().waitFor();
    await page.getByText("Trace details", { exact: true }).first().waitFor();
    assert.equal(await page.inputValue("#seek"), snapshot);
    await labLanguage.selectOption("zh-CN");
    assert.equal(
      await page.evaluate(() => sessionStorage.getItem("lk-trace-v1")),
      null,
    );
    console.log(
      "Observer to lab",
      end ? "storage" : "demo",
      JSON.stringify({
        ms: plan.durationMs,
        rows: trace.rows.length,
        points: plan.reference.points,
        missing: plan.reference.missingMs,
        changes: plan.timeline.length,
      }),
    );
    if (process.env.LAB_EXERCISE === "1") {
      if (await page.locator("#stop").isVisible())
        throw Error("another job active");
      await page.click("#run");
      await page.waitForSelector("#stop", { timeout: 8000 });
      await page.waitForSelector("#stop", {
        state: "hidden",
        timeout: plan.durationMs + 90000,
      });
      assert.match(await page.locator("#status").innerText(), /实验完成/);
      await page.locator("#report .reference").waitFor();
      await page.locator("#report .chart").waitFor();
      const runId = await page.evaluate(() => location.hash.slice(5));
      assert.match(runId, /^[a-f0-9]{16}$/);
      const r = await (
        await page.request.get(url + "/lab/api/runs/" + runId)
      ).json();
      assert.ok(r.quality.viewer.frames > 0);
      assert.equal(r.scenario.reference.points, plan.reference.points);
      assert.equal(r.applied.length, plan.timeline.length);
      console.log(
        "Run",
        runId,
        "frames",
        r.quality.viewer.frames,
        "connected",
        r.quality.viewer.flowingAtEnd,
        "bundle",
        r.jsVersion,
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
