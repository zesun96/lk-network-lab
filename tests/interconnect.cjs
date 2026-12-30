// Exercise the download only. It must not submit an experiment or alter the draft.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");

module.exports = async function testInterconnect(page, zh = false) {
  const loc = (selector) => page.locator(selector);
  const button = loc("#mesh-export");
  const dialog = loc("#mesh-dialog");
  const path = loc("#mesh-primary"),
    backup = loc("#mesh-backup");
  const before = await loc("#seek").inputValue();
  assert.equal(await button.innerText(), zh ? "级联轨迹" : "Cluster trace");
  await button.click();
  assert.equal(await path.inputValue(), "wifi");
  assert.equal(await backup.inputValue(), "");
  assert.equal(
    await loc('#mesh-backup option[value="wifi"]').evaluate(
      (o) => o.disabled && o.matches(":disabled"),
    ),
    true,
  );
  assert.equal(
    await loc("#mesh-summary").innerText(),
    zh ? "24 秒 · 3 次媒体链路变化" : "24 s · 3 media changes",
  );
  await backup.selectOption("studio");
  await path.selectOption("studio");
  assert.equal(await backup.inputValue(), "");
  assert.equal(
    await loc("#mesh-summary").innerText(),
    zh ? "24 秒 · 0 次媒体链路变化" : "24 s · 0 media changes",
  );
  if (zh) await backup.selectOption("wifi");
  else await path.selectOption("wifi");
  const prior = page.viewportSize();
  if (zh) await page.setViewportSize({ width: 390, height: 800 });
  assert.ok(
    await dialog.evaluate(
      (el) =>
        el.scrollWidth <= el.clientWidth &&
        el.getBoundingClientRect().right <= window.innerWidth,
    ),
  );
  const [download] = await Promise.all([
    page.waitForEvent("download", { timeout: 6000 }),
    loc("#mesh-download").click(),
  ]);
  assert.equal(download.suggestedFilename(), "mesh-trace.json");
  const data = await fs.readFile(await download.path(), "utf8");
  const trace = JSON.parse(data);
  assert.doesNotMatch(
    data,
    /studio|wifi|sender|viewer|Burst loss|peer|session|participant|signal|reference|name/i,
  );
  assert.doesNotMatch(data, /:\s*"/);
  assert.equal(trace.durationMs, 24000);
  assert.deepEqual(trace.paths, [
    { up: {}, down: {} },
    { up: {}, down: {} },
  ]);
  assert.deepEqual(
    trace.timeline.map((t) => t.atMs),
    [4000, 10000, 17000],
  );
  assert.ok(trace.timeline.every((t) => t.path === (zh ? 2 : 1)));
  assert.deepEqual(trace.timeline[0].down, {
    delayMs: 65,
    jitterMs: 12,
    lossPct: 3,
    burstPackets: 2,
  });
  assert.equal(trace.timeline[1].down.kbps, 400);
  assert.deepEqual(trace.timeline[2].down, {});
  await download.delete();
  await dialog.waitFor({ state: "hidden" });
  if (zh) await page.setViewportSize(prior);
  await button.click();
  await loc("#mesh-cancel").click();
  await dialog.waitFor({ state: "hidden" });
  assert.equal(await loc("#seek").inputValue(), before);
  console.log("PASS cluster trace projection", zh ? "zh-CN" : "en");
};
