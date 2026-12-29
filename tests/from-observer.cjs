// Exercise the management console and a recent synthetic Mesh observer probe.
const assert = require("node:assert/strict");
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const { setTimeout: delay } = require("node:timers/promises");
async function main() {
  const root = new URL(process.env.OBSERVER_CONSOLE);
  const align = process.argv.includes("--align-clocks");
  if (process.env.LAB_EXERCISE !== "1")
    throw Error("Requires an idle dedicated lab and LAB_EXERCISE=1");
  const get = async (path) => {
    const response = await fetch(new URL(path, root), {
      signal: AbortSignal.timeout(15000),
    });
    assert.equal(response.status, 200);
    return response.json();
  };
  const from = Date.now() - 3 * 3600000;
  const rooms = (await get("api/report?from=" + from)).Rooms;
  const room = rooms.sort((a, b) => b.Last - a.Last).find(
    (r) => /^lm-m-obs-cascade-\d+$/.test(r.Name) && r.ClientJoins === 2,
  );
  assert.ok(
    room,
    "Run tests/lan/observer.cjs cascade --names in lk-mesh before this test",
  );
  assert.equal((await get("lab/api/status")).job.active, false);
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  const errors = [];
  try {
    const page = await browser.newPage({
      viewport: { width: 1450, height: 1010 },
    });
    page.on("pageerror", (e) => errors.push(e.message));
    await page.goto(
      new URL(
        "?lang=en&room=" +
          encodeURIComponent(room.Room) +
          "&from=" +
          (room.First - 1000) +
          "&until=" +
          (room.Last + 1000),
        root,
      ).href,
    );
    await page.getByTestId("delivery").waitFor();
    const history = page
      .locator("details.notifications")
      .filter({ hasText: "Infrastructure notifications" });
    await history.locator("summary").click();
    assert.ok(
      (await history
        .locator("li")
        .filter({ hasText: "Local delivery test" })
        .count()) >= 2,
    );
    await page
      .getByRole("button", { name: "Participants", exact: true })
      .click();
    await page.locator(".lower button.peer").first().click();
    await page.locator(".trace-partner").first().selectOption({ index: 1 });
    await page.getByLabel("Trace duration", { exact: true }).selectOption("30");
    let trace;
    await page.route("**/api/replay?*", async (route) => {
      const captured = await route.fetch();
      trace = await captured.json();
      await route.fulfill({ response: captured });
    });
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.url().includes("/api/derive-group")),
      page.getByRole("button", { name: /Retest in lab/ }).click(),
    ]);
    assert.equal(trace.format, "lk-traces-v1");
    assert.equal(trace.traces.length, 2);
    assert.ok(
      !/PA_|RM_|TR_|Collector probe|m[cd]1_|[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+|Bearer /.test(
        JSON.stringify(trace),
      ),
    );
    assert.equal(response.status(), 200);
    const independent = await response.json();
    assert.equal(independent.peers.length, 2);
    assert.ok(
      independent.peers.every(
        (p) => p.role === "duplex" && p.path.length === 1,
      ),
    );
    await page.selectOption("#shared-kbps", "2048");
    assert.ok(!independent.reference.alignment);
    if (align) {
      assert.ok(trace.traces.every((t) => t.rows.filter((p) => p.kind === "clockSync").length >= 2));
      await page.check("#align-clocks");
    }
    const refit = page.waitForResponse((r) =>
      r.url().includes("/api/derive-group"),
    );
    await page.click("#fit");
    const fitted = await (await refit).json();
    assert.ok(!fitted.error, fitted.error);
    assert.ok(fitted.peers.every((p) => p.path.at(-1) === "shared"));
    if (align) {
      assert.equal(fitted.reference.alignment.length, 2);
      await page.getByTestId("clock-alignment").waitFor();
      console.log("Client clock corrections", JSON.stringify(fitted.reference.alignment));
    }
    console.log(
      "Sanitized traces",
      trace.traces.map((t) => t.rows.length),
      "changes",
      fitted.timeline.length,
      "durationMs",
      fitted.durationMs,
    );
    await page.click("#tab-cases");
    const label = (align ? "Mesh clock alignment " : "Mesh control ") + Date.now();
    await page.fill("#case-title", label);
    await page.fill("#case-limit", "2000");
    await page.click("#case-create button");
    await page.locator("#case-results h2").filter({ hasText: label }).waitFor();
    const id = await page.inputValue("#case-id");
    const resultURL = "lab/api/cases/" + id;
    assert.equal((await get(resultURL)).scenario.links.at(-1).down.kbps, 2048);
    const run = page.waitForResponse((r) =>
      r.url().endsWith("/" + id + "/run"),
    );
    await page.click("#case-run");
    const start = await run;
    assert.equal(start.status(), 202);
    const expected = (await start.json()).id;
    for (let i = 0; i < 130; i++) {
      const current = (await get("lab/api/status")).job;
      assert.equal(current.id, expected);
      if (!current.active) {
        assert.equal(current.phase, "complete", current.error);
        break;
      }
      await delay(1000);
    }
    const final = await get(resultURL);
    if (align) assert.deepEqual(final.scenario.reference.alignment, fitted.reference.alignment);
    const outcome = final.trials[0];
    console.log(
      "Real grouped case",
      id,
      outcome.verdict,
      outcome.value,
      "ms",
      outcome.reason || "",
      outcome.flowing,
    );
    assert.ok(["reproduced", "clear"].includes(outcome.verdict));
    await page
      .locator("#case-results .case-" + outcome.verdict)
      .first()
      .waitFor();
    await page.selectOption("#language", "zh-CN");
    assert.equal((await page.innerText("#tab-cases")).trim(), "回归案例");
    assert.deepEqual(errors, []);
    if (process.env.LAB_KEEP_CASE !== "1") {
      page.once("dialog", (d) => d.accept());
      await page.click("#case-delete");
      await page.waitForFunction(
        (v) => document.getElementById("case-id").value !== v,
        id,
      );
    }
  } finally {
    await browser.close();
  }
}
main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
