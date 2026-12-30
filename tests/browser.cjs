// Run from the repository root. The optional integration mode is for a dedicated lab.
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const { spawn } = require("node:child_process");
const path = require("node:path");
const { setTimeout: pause } = require("node:timers/promises");
const url = process.env.LAB_URL || "http://127.0.0.1:18797/";
const fixture = {
  format: "lk-trace-v1",
  durationMs: 8500,
  partial: false,
  rows: [
    {
      at: 2000,
      kind: "sample",
      origin: "client",
      dir: "down",
      duration: 2000,
      packets: 120,
      rtt: 50,
      jitter: 3,
    },
    {
      at: 3500,
      kind: "networkTrace",
      origin: "client",
      dir: "down",
      duration: 1500,
      packets: 95,
      lost: 5,
      rtt: 90,
      jitter: 9,
      detail: { decoded: 70, freezeMs: 400, availableKbps: 900 },
    },
    { at: 3800, kind: "network", origin: "client", reason: "offline" },
    { at: 4400, kind: "signalReconnecting", origin: "client" },
    { at: 7000, kind: "network", origin: "client", reason: "online" },
    { at: 8200, kind: "reconnected", origin: "client", duration: 3800 },
  ],
};
async function main() {
  fs.mkdirSync(".tmp", { recursive: true });
  let local, browser;
  if (!process.env.LAB_URL) {
    const browserPath =
      process.env.LAB_BROWSER ||
      "C:/Program Files/Google/Chrome/Application/chrome.exe";
    local = spawn(
      process.env.LAB_EXE || "bin/lab.exe",
      [
        "serve",
        "-addr",
        "127.0.0.1:18797",
        "-state",
        ".tmp/ui-state",
        "-sfu",
        "../lk-media-observer/bin/livekit-observed.exe",
        "-browser",
        browserPath,
        "-candidate-session",
        "dist/session-npm.js",
      ],
      { windowsHide: true, stdio: "inherit" },
    );
  }
  try {
    if (local) {
      for (let i = 0; ; i++) {
        assert.equal(local.exitCode, null, "Local lab exited before startup");
        if (await fetch(new URL("api/status", url)).then((r) => r.ok).catch(() => false)) break;
        assert.ok(i < 100, "Local lab startup timed out");
        await pause(100);
      }
    }
    browser = await chromium.launch({ channel: "chrome", headless: true });
    const context = await browser.newContext({
      viewport: { width: 1440, height: 980 },
    });
    const page = await context.newPage();
    const errors = [];
    if (process.env.LAB_EXERCISE !== "1") {
      await context.route(/\/api\/(run|cancel)$/, (route) => {
        errors.push("unexpected experiment request");
        return route.abort();
      });
    }
    page.on("pageerror", (e) => errors.push(String(e)));
    page.on("console", (m) => {
      if (m.type() === "error" && m.text().includes("Content Security Policy"))
        errors.push(m.text());
    });
    page.setDefaultTimeout(6500);
    const loc = (s) => page.locator(s);
    const click = (s) => loc(s).click();
    const done = async () => {
      await click("#save");
      await loc("#dialog[open] #form-error:not([hidden]),#dialog:not([open])")
        .first()
        .waitFor({ state: "attached" });
      if (await loc("#dialog").isVisible())
        throw Error(await loc("#form-error").innerText());
    };
    await page.goto(url);
    await loc("#map .network").waitFor();
    assert.equal(await loc("#presets button").count(), 8);
    assert.equal(await loc("#language").inputValue(), "en");
    assert.match(await loc("#title").innerText(), /Burst loss and recovery/);
    assert.match(await loc("#map").innerText(), /Clear both ways/);
    assert.ok(
      await page.evaluate(() =>
        [...document.querySelectorAll("#presets button")].every((button) => {
          const label = button.querySelector("span").getBoundingClientRect();
          const time = button.querySelector("small").getBoundingClientRect();
          return (
            label.right + 5 <= time.left &&
            time.right <= button.getBoundingClientRect().right
          );
        }),
      ),
      "preset labels and durations have separate space",
    );
    await loc("#seek").evaluate((el) => {
      el.value = "4000";
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const initialSeek = await loc("#seek").inputValue();
    await require("./interconnect.cjs")(page);
    const preset = await loc("#presets .active").getAttribute("data-preset");
    for (const width of [390, 980, 1440]) {
      await page.setViewportSize({ width, height: 980 });
      await page.waitForTimeout(130);
      assert.equal(
        await page.evaluate(() => document.documentElement.scrollWidth),
        width,
      );
    }
    await loc("#language").selectOption("zh-CN");
    assert.equal(await loc("#seek").inputValue(), initialSeek);
    assert.equal(
      await loc("#presets .active").getAttribute("data-preset"),
      preset,
    );
    assert.match(await loc("#title").innerText(), /突发丢包/);
    await page.reload();
    await loc("#map .network").waitFor();
    assert.equal(await loc("#language").inputValue(), "zh-CN");
    await require("./interconnect.cjs")(page, true);
    await page.screenshot({ path: ".tmp/editor.png" });
    if (!process.env.LAB_URL || process.env.LAB_SCENARIOS === "1")
      await require("./scenarios.cjs")(page, url);
    const seek = (ms) =>
      loc("#seek").evaluate((el, t) => {
        el.value = String(t);
        el.dispatchEvent(new Event("input", { bubbles: true }));
      }, ms);
    const checkDown = async (delay, jitter, loss, burst, kbps = 0) => {
      for (const [key, value] of Object.entries({
        delayMs: delay,
        jitterMs: jitter,
        lossPct: loss,
        burstPackets: burst,
        kbps,
      })) {
        const control = loc(`[name="down${key}"]`);
        assert.ok(await control.isVisible(), key);
        assert.equal(await control.inputValue(), String(value), key);
      }
    };
    const readDraft = async () => {
      await click("#json");
      const draft = JSON.parse(await loc('[name="json"]').inputValue());
      await click("#cancel");
      return draft;
    };
    const wifi = '[data-node="wifi"]';
    const viewer = '[data-node="viewer"]';
    const original = await readDraft();
    assert.equal(await loc("#seek").inputValue(), "4000");
    await click(viewer);
    const summary = loc(".profile-preview");
    assert.match(
      await summary.innerText(),
      /↓ 延迟 65 ms · 抖动 12 ms · 丢包 3% · 连丢 2 包/,
    );
    await page.screenshot({ path: ".tmp/preview-viewer.png" });
    await click('[data-profile="wifi"][data-source="0"]');
    await checkDown(65, 12, 3, 2);
    assert.equal(await loc('[name="at"]').inputValue(), "4000");
    await page.screenshot({ path: ".tmp/preview-link.png" });
    await loc('[name="downlossPct"]').fill("4.5");
    page.once("dialog", (d) => d.dismiss());
    await loc("#profile-stage").selectOption("1");
    assert.equal(await loc("#profile-stage").inputValue(), "0");
    await checkDown(65, 12, 4.5, 2);
    await done();
    const changed = structuredClone(original);
    changed.timeline[0].down.lossPct = 4.5;
    assert.deepEqual(await readDraft(), changed);
    await seek(9999);
    await click(wifi);
    await checkDown(65, 12, 4.5, 2);
    await loc("#profile-stage").selectOption("-1");
    await checkDown(0, 0, 0, 0);
    await loc("#profile-stage").selectOption("1");
    await checkDown(120, 35, 9, 4, 400);
    await loc("#profile-stage").selectOption("2");
    await checkDown(0, 0, 0, 0);
    assert.ok(await loc('[name="down"]').isChecked());
    await click("#cancel");
    for (const [ms, index] of [
      [3999, -1],
      [4000, 0],
      [10000, 1],
      [17000, 2],
    ]) {
      await seek(ms);
      await click(wifi);
      assert.equal(await loc("#profile-stage").inputValue(), String(index));
      await click("#cancel");
    }
    assert.ok(await loc("#save-scene").isVisible());
    page.once("dialog", (d) => d.accept());
    await click('[data-preset="0"]');
    assert.deepEqual(await readDraft(), original);
    await page.setViewportSize({ width: 390, height: 844 });
    await click(viewer);
    assert.equal(
      await loc("#dialog").evaluate((el) => el.scrollWidth <= el.clientWidth),
      true,
    );
    await click('[data-profile="wifi"][data-source="0"]');
    await checkDown(65, 12, 3, 2);
    assert.equal(
      await loc("#dialog").evaluate((el) => el.scrollWidth <= el.clientWidth),
      true,
    );
    await click("#cancel");
    await page.setViewportSize({ width: 1440, height: 980 });
    const mixed = structuredClone(original);
    mixed.timeline.splice(1, 0, {
      atMs: 5000,
      link: "wifi",
      up: { delayMs: 17 },
    });
    await click("#json");
    await loc('[name="json"]').fill(JSON.stringify(mixed));
    await done();
    await seek(6000);
    await click(viewer);
    assert.match(await summary.innerText(), /↑ 延迟 17 ms/);
    assert.match(await summary.innerText(), /↓ 延迟 65 ms/);
    await click('[data-profile="wifi"][data-source="1"]');
    assert.match(
      await loc("#inherited-down").innerText(),
      /4 s 下行 · 延迟 65 ms/,
    );
    await loc('[name="down"]').check();
    await checkDown(65, 12, 3, 2);
    await click("#cancel");
    page.once("dialog", (d) => d.accept());
    await click('[data-preset="5"]');
    assert.equal(await loc("#map .shared").count(), 1);
    await page.screenshot({ path: ".tmp/shared.png" });
    await click(viewer);
    assert.match(await summary.innerText(), /共享链路/);
    assert.match(await summary.innerText(), /限速 400 kbps/);
    await click("#cancel");
    await click('[data-preset="6"]');
    await click('[data-at="11000"]');
    assert.ok(await loc('.node[data-node="cellular"]').isVisible());
    await click(viewer);
    assert.match(await summary.innerText(), /viewer → cellular → SFU/);
    assert.match(await summary.innerText(), /限速 1600 kbps/);
    await click("#cancel");
    await click("#new-link");
    await loc('#fields [name="id"]').fill("fiber");
    await loc('#fields [name="downkbps"]').fill("680");
    await done();
    await click('[data-node="viewer"]');
    await click('[data-hop="fiber"]');
    await done();
    await click("#new-peer");
    await loc('#fields [name="id"]').fill("guest");
    await click('[data-hop="fiber"]');
    await done();
    await click("#new-effect");
    await loc('#fields [name="at"]').fill("12000");
    await loc('#fields [name="downlossPct"]').fill("11");
    await done();
    await page.getByText("↓ 丢包 11%", { exact: true }).waitFor();
    await click("#new-action");
    await loc('#fields [name="at"]').fill("20000");
    await loc('#fields [name="rebind"]').check();
    await done();
    await click("#json");
    const custom = JSON.parse(await loc("textarea").inputValue());
    assert.equal(custom.peers.length, 3);
    assert.equal(custom.links.at(-1).down.kbps, 680);
    assert.deepEqual(custom.peers[1].path, ["wifi", "fiber"]);
    assert.ok(custom.timeline.at(-1).rebind);
    await click("#cancel");
    const download = page.waitForEvent("download");
    await click("#export");
    assert.equal((await download).suggestedFilename(), "network-scenario.json");
    page.once("dialog", (d) => d.accept());
    await loc("#upload").setInputFiles({
      name: "trace.json",
      mimeType: "application/json",
      buffer: Buffer.from(JSON.stringify(fixture)),
    });
    await loc("#capture .reference").waitFor();
    await loc("#align-clocks").check();
    await loc("#step").selectOption("250");
    await click("#fit");
    await page.getByText(/每位参与者至少需要两次独立校时/).waitFor();
    assert.equal(await loc("#align-clocks").isChecked(), false);
    assert.equal(await loc("#step").inputValue(), "0");
    assert.equal(await page.getByTestId("clock-alignment").count(), 0);
    const timed = structuredClone(fixture);
    for (const at of [1200, 7200])
      timed.rows.push({ at, origin: "client", kind: "clockSync",
        detail: { clockMs: -1000, uncertaintyMs: 4 } });
    const imported = page.waitForResponse((r) => r.url().endsWith("/api/derive") && r.ok());
    await loc("#upload").setInputFiles({
      name: "timed.json", mimeType: "application/json",
      buffer: Buffer.from(JSON.stringify(timed)),
    });
    await imported;
    await page.waitForFunction(() => !document.querySelector("#align-clocks").checked);
    await loc("#align-clocks").check();
    await loc("#rate").check();
    await click("#fit");
    await page.getByText(/已将 WebRTC 估计带宽/).waitFor();
    const adjusted = page.getByTestId("clock-alignment");
    assert.match(await adjusted.innerText(), /-1000 ± 9 毫秒/);
    // Hold a completed older response until the newer fit is visible.
    let release;
    const pending = new Promise((done) => { release = done; });
    await page.route("**/api/derive", async (route) => {
      if (route.request().postDataJSON().options.stepMs !== 250)
        return route.continue();
      const response = await route.fetch();
      await pending;
      await route.fulfill({ response });
    });
    const delayed = page.waitForResponse((r) =>
      r.url().endsWith("/api/derive") && r.request().postDataJSON().options.stepMs === 250);
    await loc("#step").selectOption("250");
    await click("#fit");
    await loc("#step").selectOption("500");
    await click("#fit");
    await loc("#capture .reference .sub").filter({ hasText: "500 ms" }).first().waitFor();
    release();
    await (await delayed).finished();
    await page.evaluate(() => new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await page.unroute("**/api/derive");
    assert.equal(await loc("#step").inputValue(), "500");
    assert.match(await loc("#capture .reference").innerText(), /500 ms/);
    await loc("#language").selectOption("en");
    assert.match(await adjusted.innerText(), /-1000 ± 9 ms from 2 measurements/);
    await loc("#language").selectOption("zh-CN");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.screenshot({ path: ".tmp/mobile.png", fullPage: true });
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      390,
    );
    await page.setViewportSize({ width: 1440, height: 980 });
    assert.equal(await loc("#notice").isVisible(), false);
    if (process.env.LAB_EXERCISE === "1") {
      if (await loc("#stop").isVisible()) throw Error("lab is busy");
      await click("#run");
      await loc("#stop").waitFor();
      await page.waitForFunction(
        () =>
          document.querySelector("#status").textContent.includes("正在施加"),
        null,
        { timeout: 60000 },
      );
      await click("#stop");
      await page.getByText("实验已取消").waitFor({ timeout: 15000 });
      await click('[data-preset="1"]');
      if (await loc("#candidate").isVisible()) await loc("#candidate").check();
      await click("#run");
      await loc("#stop").waitFor();
      await loc("#stop").waitFor({ state: "hidden", timeout: 130000 });
      assert.match(await loc("#status").innerText(), /实验完成/);
      await click("#tab-compare");
      await loc("#groups table").waitFor();
      await page.screenshot({ path: ".tmp/compare.png" });
      await click("#tab-report");
      await loc("#report .chart").waitFor();
      await page.screenshot({ path: ".tmp/report.png", fullPage: true });
      await click("#load-run");
      assert.match(await loc("#title").innerText(), /干净链路/);
      await page.setViewportSize({ width: 390, height: 844 });
      await click("#tab-report");
      assert.equal(
        await page.evaluate(() => document.documentElement.scrollWidth),
        390,
      );
    }
    assert.deepEqual(errors, []);
    console.log(
      "Browser OK: topology, paths, effective profiles, stage edits, timeline, download, trace import, rate fitting, 390px mobile" +
        (process.env.LAB_EXERCISE === "1"
          ? ", cancellation, run, report and comparison"
          : ""),
    );
  } finally {
    if (browser) await browser.close();
    if (local && local.exitCode === null) local.kill();
  }
}
main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
