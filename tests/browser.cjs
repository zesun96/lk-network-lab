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
      "bin/lab.exe",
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
    browser = await chromium.launch({ channel: "chrome", headless: true });
    const page = await browser.newPage({
      viewport: { width: 1440, height: 980 },
    });
    const errors = [];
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
    assert.match(await loc("#title").innerText(), /突发丢包/);
    await page.screenshot({ path: ".tmp/editor.png" });
    await click('[data-preset="5"]');
    assert.equal(await loc("#map .shared").count(), 1);
    await page.screenshot({ path: ".tmp/shared.png" });
    await click('[data-preset="6"]');
    await click('[data-at="11000"]');
    assert.ok(await loc('.node[data-node="cellular"]').isVisible());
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
    await loc("#upload").setInputFiles({
      name: "trace.json",
      mimeType: "application/json",
      buffer: Buffer.from(JSON.stringify(fixture)),
    });
    await loc("#capture .reference").waitFor();
    await loc("#rate").check();
    await click("#fit");
    await page.getByText(/已将 WebRTC 估计带宽/).waitFor();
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
      "Browser OK: topology, paths, profiles, timeline, download, trace import, rate fitting, 390px mobile" +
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
