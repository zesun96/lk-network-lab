// Explicitly opt in to one live run in a two-phone virtual workspace.
// No physical inventory, other room or arbitrary media endpoint is accepted.
const assert = require("node:assert/strict");
const { chromium } = require("../../client-sdk-js/node_modules/playwright");

async function verify() {
  assert.equal(
    process.env.LK_PVE_TEST,
    "1",
    "Set LK_PVE_TEST=1 for the synthetic PVE call",
  );
  const root = new URL("pve/", process.env.LAB_PVE_URL);
  assert.equal(root.protocol, "http:");
  const browser = await chromium.launch({
    channel: "chrome",
    headless: true,
    args: ["--no-proxy-server"],
  });
  try {
    const ctx = await browser.newContext({
      viewport: { width: 1540, height: 1000 },
    });
    const page = await ctx.newPage();
    page.setDefaultTimeout(30000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const api = async (path, data) => {
      const url = new URL("api/physical/" + path, root).href;
      const response = data
        ? await ctx.request.post(url, { headers: { "X-Lab": "1" }, data })
        : await ctx.request.get(url);
      assert.ok(response.ok(), path + " HTTP " + response.status());
      return await response.json();
    };
    const state = await api("status");
    assert.equal(state.active, null);
    assert.ok(
      state.policyReady &&
        state.managed &&
        !state.virtual.call &&
        !state.virtual.starting,
    );
    assert.deepEqual(
      state.virtual.peers.map((p) => [p.id, p.online]),
      [
        ["a", true],
        ["b", true],
      ],
    );
    assert.deepEqual(
      state.agent.ports.map((p) => [p.id, p.subnet, p.vlan]),
      [
        ["a", "10.61.10.0/24", 110],
        ["b", "10.61.20.0/24", 120],
      ],
    );
    await page.goto(new URL("physical.html?lang=en", root).href);
    await page.waitForSelector("#start-call:enabled");
    await page.selectOption("#target", "a");
    await page.selectOption("#registered", "phone-a");
    assert.equal(await page.inputValue("#client"), "10.61.10.20");
    await page.selectOption("#direction", "down");
    await page.selectOption("#source", "preset-0");
    await page.click("#preview");
    await page.waitForSelector("#compiled table");
    assert.match(await page.innerText("#compiled"), /65 ms/);
    assert.equal(await page.isDisabled("#live-run"), true);
    async function send(button, path) {
      const [res] = await Promise.all([
        page.waitForResponse(
          (r) =>
            r.url() === new URL("api/physical/" + path, root).href &&
            r.request().method() === "POST",
        ),
        page.click(button),
      ]);
      assert.ok(res.ok(), path + " HTTP " + res.status());
      return res.json();
    }
    let call, run;
    try {
      call = await send("#start-call", "call");
      assert.ok(call.call);
      await page.waitForSelector("#live-run:enabled");
      await page.click("#live-run");
      assert.match(await page.innerText("#review"), /10\.61\.10\.20/);
      assert.match(await page.innerText("#review"), /Downstream/);
      await page.check("#approve");
      run = await send("#confirm-live", "run");
      assert.equal(run.target, "a");
      assert.equal(run.joinId, "pve-" + call.call);
      await page.waitForSelector("#active:visible");
      if (process.env.LAB_PVE_SCREENSHOT === "1") {
        await page.waitForFunction(
          () => document.querySelector("#progress").value > 0.54,
          undefined,
          { timeout: 30000 },
        );
        await page.evaluate(() => window.scrollTo(0, 0));
        await page.screenshot({ path: ".tmp/pve-live.png" });
      }
      const reportButton = '#runs [data-report="' + run.id + '"]';
      await page.waitForSelector(reportButton, { timeout: 40000 });
      const report = await api("runs/" + run.id);
      assert.equal(report.state, "completed");
      assert.equal(report.recovery.confirmed, true);
      assert.equal(report.confirmedMs.length, 4);
      assert.equal(report.burstModel, "gemodel");
      assert.ok(report.down.drops > 0 && report.up.drops === 0);
      const names = new Set(report.sfuRows.map((x) => x.peer));
      assert.ok(names.has("virtual-a") && names.has("virtual-b"));
      assert.ok(report.controlStart && report.samples.some((s) => s.control));
      assert.ok(
        report.samples.some((s) =>
          s.virtual?.peers.every((p) => p.joined && p.received > 0),
        ),
      );
      await page.click(reportButton);
      await page.waitForSelector("#report-dialog[open]");
      assert.match(await page.textContent("#details"), /virtual-a/);
      assert.match(await page.textContent("#details"), /Peak control time/);
      await page.click("#reload");
      await page.click("#stop-call");
      await page.waitForSelector("#start-call:enabled");
      assert.deepEqual(errors, []);
      console.log(
        "PASS PVE browser call, burst loss, report and clean stop",
        run.id,
        report.confirmedMs,
        "drops",
        report.down.drops,
        "SFU rows",
        report.sfuRows.length,
      );
    } finally {
      const s = await api("status");
      if (run && s.active?.id === run.id) await api("stop", { id: run.id });
      if (call?.call && s.virtual.call === call.call)
        await api("call", { start: false, id: call.call });
    }
  } finally {
    await browser.close();
  }
}
verify().catch((e) => {
  console.error(e.message);
  process.exitCode = 1;
});
