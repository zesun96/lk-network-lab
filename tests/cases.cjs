// Run against a dedicated, idle lab. Synthetic calls use the lab's own relay.
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const { setTimeout: delay } = require("node:timers/promises");
const url = process.env.LAB_URL || "http://127.0.0.1:18798/";
async function main() {
  if (process.env.LAB_EXERCISE !== "1")
    throw Error("Set LAB_EXERCISE=1 for isolated synthetic media");
  let local, browser;
  if (!process.env.LAB_URL) {
    const dir = fs.mkdtempSync(".tmp/case-proof-");
    local = spawn(
      process.env.LAB_EXE || "bin/lab.exe",
      [
        "serve",
        "-addr",
        "127.0.0.1:18798",
        "-state",
        dir,
        "-sfu",
        "../lk-media-observer/bin/livekit-observed.exe",
        "-browser",
        process.env.LAB_BROWSER ||
          "C:/Program Files/Google/Chrome/Application/chrome.exe",
        "-candidate-session",
        "dist/session-npm.js",
      ],
      { windowsHide: true, stdio: "inherit" },
    );
  }
  const get = async (path) => {
    const r = await fetch(new URL("api/" + path, url));
    assert.equal(r.status, 200, path);
    return r.json();
  };
  try {
    if (local)
      for (let i = 0; i < 100; i++) {
        assert.equal(local.exitCode, null);
        if (await get("status").catch(() => null)) break;
        await delay(100);
      }
    assert.ok(!(await get("status")).job.active, "lab busy");
    const catalog = await get("catalog");
    assert.equal(catalog.cases, true);
    browser = await chromium.launch({ channel: "chrome", headless: true });
    const page = await browser.newPage({
      viewport: { width: 1440, height: 980 },
    });
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    page.on("dialog", (d) => d.accept());
    await page.goto(url);
    await page.waitForSelector("#tab-cases:visible");
    const base = structuredClone(catalog.presets[1]);
    base.durationMs = 11000;
    for (const fault of [true, false]) {
      const plan = {
        ...base,
        name: (fault ? "gap" : "baseline") + "-" + Date.now(),
        timeline: fault
          ? [
              { atMs: 2000, link: "wifi", down: { blocked: true } },
              { atMs: 6000, link: "wifi", down: {} },
            ]
          : [],
      };
      await page
        .locator("#upload")
        .setInputFiles({
          name: "case.json",
          mimeType: "application/json",
          buffer: Buffer.from(JSON.stringify(plan)),
        });
      await page.locator("#title").filter({ hasText: plan.name }).waitFor();
      await page.click("#tab-cases");
      await page.fill("#case-limit", "2000");
      await page.click("#case-create button");
      await page
        .locator("#case-results h2")
        .filter({ hasText: plan.name })
        .waitFor();
      const id = await page.inputValue("#case-id");
      assert.match(id, /^[0-9a-f]{16}$/);
      if (fault) {
        await page.selectOption("#language", "zh-CN");
        assert.equal((await page.innerText("#tab-cases")).trim(), "回归案例");
        assert.equal(await page.inputValue("#case-limit"), "2000");
        await page.reload();
        await page
          .locator("#case-results h2")
          .filter({ hasText: plan.name })
          .waitFor();
        assert.equal(await page.inputValue("#case-id"), id);
        await page.evaluate(() => {
          history.replaceState(null, "", "#case-0000000000000000");
        });
        await page.reload();
        await page.waitForFunction(
          () =>
            document.getElementById("case-id").options.length > 0 &&
            !location.hash,
        );
        assert.equal(await page.inputValue("#case-id"), "");
        assert.equal(await page.isDisabled("#case-run"), true);
        await page.selectOption("#case-id", id);
        await page.locator("#case-results h2").waitFor();
        await page.setViewportSize({ width: 390, height: 844 });
        assert.equal(
          await page.evaluate(() => document.documentElement.scrollWidth),
          390,
          "mobile layout",
        );
        await page.setViewportSize({ width: 1440, height: 980 });
      }
      const ab = fault && catalog.builds.length >= 2;
      await page
        .locator("#case-ab")
        .setChecked(ab, { force: false })
        .catch((e) => {
          if (ab) throw e;
        });
      const start = page.waitForResponse((r) =>
        r.url().endsWith("/" + id + "/run"),
      );
      await page.click("#case-run");
      const res = await start;
      assert.equal(res.status(), 202);
      const job = await res.json();
      for (let i = 0; i < 160; i++) {
        const progress = (await get("status")).job;
        assert.equal(progress.id, job.id);
        if (!progress.active) {
          assert.equal(progress.phase, "complete", progress.error);
          break;
        }
        await delay(1000);
      }
      const saved = await get("cases/" + id);
      console.log(
        "Case",
        saved.fingerprint,
        saved.trials.map((v) => [
          v.build,
          v.verdict,
          v.reason,
          v.value,
          v.flowing,
        ]),
      );
      const expected = fault ? "reproduced" : "clear";
      assert.equal(saved.trials.length, ab ? 2 : 1);
      assert.ok(saved.trials.every((v) => v.verdict === expected));
      await page
        .locator("#case-results .case-" + expected)
        .first()
        .waitFor();
      const direct = await get("runs/" + saved.trials[0].run);
      assert.equal(direct.caseId, id);
      await page.setViewportSize({ width: 390, height: 844 });
      assert.equal(
        await page.evaluate(() => document.documentElement.scrollWidth),
        390,
        "mobile results",
      );
      await page.setViewportSize({ width: 1440, height: 980 });
      await page.click("#case-delete");
      await page.waitForFunction(
        (v) => document.getElementById("case-id").value !== v,
        id,
      );
      await page.selectOption("#language", "en");
      await page.click("#tab-edit");
    }
    assert.deepEqual(errors, []);
    console.log("Case library OK");
  } finally {
    if (browser) await browser.close();
    if (local && local.exitCode === null) local.kill();
  }
}
main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
