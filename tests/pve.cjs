// Read-only Playwright checks for an opted-in PVE workspace.
// Use the same function inside the authenticated QA browser or on the trusted LAN.
const assert = require("node:assert/strict");

async function checkPVE(page, lab, requireReport = false) {
  const base = new URL(lab);
  const go = (path) => page.goto(new URL(path, base).href);
  await go("");
  await page.locator("#pve:visible").waitFor();
  await page.selectOption("#language", "en");
  assert.equal(
    new URL(await page.getAttribute("#pve", "href")).pathname,
    base.pathname + "pve/physical.html",
  );
  const popup = page.waitForEvent("popup");
  await page.click("#send-pve");
  const tab = await popup;
  try {
    await tab.waitForFunction(
      () => document.querySelector("#source")?.value === "import",
    );
    await tab.locator("#health.online").waitFor();
    await tab.locator("#virtual-peers article:nth-child(2)").waitFor();
    assert.equal(await tab.innerText("h1:visible"), "PVE virtual network");
    assert.equal(await tab.locator("#map .choice").count(), 2);
    assert.equal(
      new URL(await tab.getAttribute("#editor", "href")).pathname,
      base.pathname,
    );
    await tab.click("#preview");
    await tab.locator("#compiled table").waitFor();
    assert.match(await tab.innerText("#compiled"), /65 ms/);
    if (await tab.isVisible("#start-call")) {
      assert.equal(await tab.isDisabled("#live-run"), true);
    }
    await tab.click('[data-id="b"]');
    await tab.selectOption("#registered", "phone-b");
    assert.equal(await tab.inputValue("#client"), "10.61.20.20");
    await tab.selectOption("#language", "zh-CN");
    assert.equal(await tab.innerText("h1:visible"), "PVE 虚拟网络");
    assert.match(await tab.innerText("#virtual"), /虚拟终端 A/);
    await tab.setViewportSize({ width: 390, height: 844 });
    assert.equal(
      await tab.evaluate(() => document.documentElement.scrollWidth),
      390,
    );
    await tab.setViewportSize({ width: 1440, height: 950 });
    if (requireReport) {
      const history = await tab.evaluate(
        async () => (await (await fetch("api/physical/status")).json()).history,
      );
      const run = history.find(
        (x) => x.live && !x.move && x.state === "completed",
      );
      assert.ok(run, "Expected a completed virtual media test");
      await tab.click('#runs [data-report="' + run.id + '"]');
      await tab.locator("#report-dialog[open]").waitFor();
      assert.match(await tab.textContent("#details"), /RTP 采样/);
      assert.match(await tab.textContent("#details"), /virtual-a/);
      const download = tab.waitForEvent("download");
      await tab.click("#export-report");
      const file = await download;
      const stream = await file.createReadStream();
      const chunks = [];
      for await (const part of stream) chunks.push(part);
      const r = JSON.parse(Buffer.concat(chunks).toString());
      assert.equal(r.state, "completed");
      assert.ok(r.sfuRows.length > 0 && r.samples.some((s) => s.virtual));
      assert.ok(!JSON.stringify(r).includes("Bearer "));
      await tab.click("#reload");
      assert.equal(await tab.inputValue("#target"), r.target);
    }
    await tab.click("#devices");
    await tab.waitForSelector("#content:visible");
    assert.equal(
      new URL(tab.url()).pathname,
      base.pathname + "pve/devices.html",
    );
    assert.equal(await tab.innerText("#virtual-label"), "PVE 虚拟网络");
    await tab.selectOption("#language", "en");
    assert.equal(await tab.innerText("#virtual-label"), "PVE virtual network");
    await tab.click("#traffic");
    await tab.locator("#health.online").waitFor();
    await tab.click("#editor");
    await tab.locator("#map .network").waitFor();
    assert.equal(new URL(tab.url()).pathname, base.pathname);
  } finally {
    await tab.close();
  }
  await go("physical.html");
  await page.waitForSelector("#map .choice");
  assert.ok(await page.isHidden("#virtual"));
  console.log(
    "PASS " +
      base.protocol +
      " PVE draft, languages, phone selection, mobile layout, device links and separate physical inventory" +
      (requireReport ? ", report download and replay" : ""),
  );
}

module.exports = checkPVE;

if (require.main === module) {
  const { chromium } = require("../../client-sdk-js/node_modules/playwright");
  (async () => {
    const url = new URL(process.env.LAB_PVE_URL);
    assert.equal(url.protocol, "http:");
    const browser = await chromium.launch({
      channel: "chrome",
      headless: true,
      args: ["--no-proxy-server"],
    });
    try {
      const ctx = await browser.newContext();
      ctx.setDefaultTimeout(14000);
      const errors = [];
      ctx.on("page", (p) => p.on("pageerror", (e) => errors.push(e.message)));
      const page = await ctx.newPage();
      await checkPVE(page, url, process.env.LAB_PVE_REPORT === "1");
      assert.deepEqual(errors, []);
    } finally {
      await browser.close();
    }
  })().catch((err) => {
    console.error(err.message);
    process.exitCode = 1;
  });
}
