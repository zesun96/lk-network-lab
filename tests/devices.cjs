// Run with node tests/devices.cjs. Only local, simulated operations are allowed.
const assert = require("node:assert/strict");
const path = require("node:path");
const runBrowser = require("./physical-fixture.cjs");

async function exercise(context, origin) {
  const page = await context.newPage();
  const capture = async (name) => {
    if (process.env.LAB_CAPTURE)
      await page.screenshot({
        path: path.join(process.env.LAB_CAPTURE, name + ".png"),
        fullPage: true,
        animations: "disabled",
      });
  };
  const saved = async (p = page) => {
    await p.click("#save");
    await p.locator("#save:disabled").waitFor();
    await p.locator("#notice").waitFor();
  };
  const phone = '#nodes [data-node="qa-phone"]';
  const remove = async () => {
    await page.click('#detail-buttons [data-action="remove"]');
    await page.click("#ok");
    await page.locator(phone).waitFor({ state: "detached" });
  };
  await page.setViewportSize({ width: 1440, height: 936 });
  await page.goto(origin + "/devices.html");
  await page.locator("#nodes [data-node]").first().waitFor();
  assert.equal(await page.innerText("h1"), "Devices & topology");
  assert.equal(await page.locator("#nodes [data-node]").count(), 5);
  await capture("devices-initial");
  for (const [layout, count, port] of [
    ["bridge", 5, "110"],
    ["vlan", 5, "110"],
    ["routers", 4, "Untagged"],
    ["direct", 4, "Untagged"],
    ["roam", 5, "110"],
    ["blank", 0, ""],
  ]) {
    await page.click("#templates");
    await page.check('#template-list input[value="' + layout + '"]');
    if (layout === "bridge") await capture("devices-templates");
    await page.click("#use-template");
    await page.locator("#template-dialog").waitFor({ state: "hidden" });
    assert.equal(await page.locator("#nodes [data-node]").count(), count);
    if (count) {
      const info = await page.innerText("#detail");
      assert.ok(info.includes(port) && info.includes("Monitor only"), info);
    } else assert.ok(await page.isDisabled("#connect"));
    await page.click("#undo");
    await page.locator("#undo:disabled").waitFor();
    await page.waitForSelector('#nodes [data-node="ap-1"]');
    await page.waitForFunction(
      () =>
        document.querySelector("#sync-state").textContent === "Offline design",
    );
  }
  await page.click("#templates");
  await page.click("#use-template");
  await page.waitForSelector("#template-dialog", { state: "hidden" });
  await page.locator('#nodes [data-node="ap-1"]').click();
  await page.click('#detail-buttons [data-action="wire"]');
  await page.selectOption("#scope", "clients");
  await page.click("#wire-apply");
  await page.waitForSelector("#wire-dialog", { state: "hidden" });
  await page.click("#review");
  await page.locator("#review-dialog[open]").waitFor();
  assert.match(
    await page.innerText("#issues"),
    /connect at least one registered client/i,
  );
  await page.click("#review-dialog [data-close]");
  await page.click("#new");
  await page.fill("#device-id", "qa-phone");
  await page.fill("#device-name", "Test phone");
  await page.fill("#address", "8.8.8.8");
  await page.click("#asset-apply");
  await page.locator("#asset-error").waitFor();
  await page.fill("#address", "10.61.10.20");
  await page.click("#asset-apply");
  await page.locator(phone).waitFor();
  await page.click("#connect");
  assert.equal(await page.inputValue("#from"), "qa-phone");
  await page.selectOption("#to", "ap-1");
  await page.click("#wire-apply");
  await page.waitForSelector("#wire-dialog", { state: "hidden" });
  assert.match(await page.innerText("#detail"), /110/);
  await page.click("#undo");
  await page.waitForSelector('#cables [data-cable="qa-phone"]', {
    state: "detached",
  });
  await page.click("#redo");
  await page.waitForSelector('#cables [data-cable="qa-phone"]');
  const box = await page.locator(phone).boundingBox();
  const x = box.x + box.width / 2,
    y = box.y + box.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 5, y + 32, { steps: 5 });
  await page.mouse.up();
  await page.waitForFunction(
    (start) =>
      document.querySelector('[data-node="qa-phone"]').getBoundingClientRect()
        .y >
      start + 14,
    box.y,
  );
  await page.click("#arrange");
  await page.waitForFunction(
    (start) =>
      Math.abs(
        document.querySelector('[data-node="qa-phone"]').getBoundingClientRect()
          .y - start,
      ) < 2,
    box.y,
  );
  await saved();
  await page.locator("#detail-buttons a").waitFor();
  await page.reload();
  await page.locator(phone).click();
  assert.match(await page.innerText("#detail"), /10\.61\.10\.20/);
  await page.locator("#review:enabled").waitFor();
  await capture("devices");
  await page.click("#review");
  await page.locator("#review-dialog[open]").waitFor();
  assert.ok(await page.isDisabled("#deploy"));
  assert.ok(
    JSON.parse(await page.textContent("#policy")).rules.some(
      (r) =>
        r.port === "a" &&
        r.vlan === 110 &&
        r.scope === "clients" &&
        r.maxSeconds === 60 &&
        r.clients[0] === "10.61.10.20",
    ),
  );
  await capture("devices-configuration");
  await page.click("#review-dialog [data-close]");
  await page.click("#detail-buttons a");
  await page.waitForSelector("#health.offline");
  assert.equal(await page.inputValue("#target"), "a");
  assert.equal(await page.inputValue("#registered"), "qa-phone");
  assert.equal(await page.inputValue("#client"), "10.61.10.20");
  assert.ok(!(await page.isVisible("#edit-topology")));
  await page.click("#preview");
  await page.waitForSelector("#dry-run:enabled");
  assert.ok(await page.isDisabled("#live-run"));
  await capture("devices-flow");
  await page.goto(origin + "/devices.html");
  await page.locator('#nodes [data-node="ap-1"]').click();
  await page.click('#detail-buttons [data-action="move"]');
  await page.click("#move-preview");
  await page.waitForSelector("#move-rehearse:enabled");
  assert.match(await page.innerText("#move-details"), /Test phone/);
  assert.ok(await page.isDisabled("#move-apply"));
  await page.click("#move-rehearse");
  await page.waitForSelector("#job");
  await page.click("#stop");
  await page.waitForSelector("#job", { state: "hidden" });
  await page.fill("#search", "10.61.10.20");
  assert.equal(await page.locator("#rows tbody tr").count(), 1);
  await page.click('#rows [data-action="focus"]');
  await page.click('#detail-buttons [data-action="edit"]');
  await page.fill("#device-name", "Lab phone");
  await page.click("#asset-apply");
  await page.getByText("Lab phone", { exact: true }).first().waitFor();
  await saved();
  const downloaded = page.waitForEvent("download");
  await page.click("#export");
  const file = await (await downloaded).path();
  await remove();
  await page.setInputFiles("#file", file);
  await page.click("#ok");
  await page.waitForSelector(phone);
  await page.locator(phone).click();
  await remove();
  await saved();
  await page.click("#history");
  await page.locator('#versions [data-action="restore"]').first().click();
  await page.click("#ok");
  await page.waitForSelector(phone);
  await page.locator(phone).click();
  assert.match(await page.innerText("#detail"), /Lab phone/);

  // Older drafts stay intact and cannot overwrite a concurrent edit.
  const other = await context.newPage();
  await other.goto(origin + "/devices.html");
  await other.waitForSelector(phone);
  await page.click('#detail-buttons [data-action="edit"]');
  await page.fill("#device-name", "Unpublished");
  await page.click("#asset-apply");
  await page.waitForSelector("#save:enabled");
  await other.locator(phone).click();
  await other.click('#detail-buttons [data-action="edit"]');
  await other.fill("#device-name", "Newer name");
  await other.click("#asset-apply");
  await saved(other);
  await page.waitForSelector("#stale");
  assert.ok(await page.isDisabled("#save"));
  assert.match(await page.innerText("#detail"), /Unpublished/);
  await page.click("#refresh");
  await page.click("#ok");
  await page.waitForSelector("#stale", { state: "hidden" });
  assert.match(await page.innerText("#detail"), /Newer name/);
  await other.close();
  await page.click("#clear-search");
  await page.selectOption("#language", "zh-CN");
  assert.equal(await page.innerText("h1"), "设备与拓扑");
  await page.setViewportSize({ width: 390, height: 844 });
  await capture("devices-mobile");
  assert.equal(
    await page.evaluate(() => document.documentElement.scrollWidth),
    390,
  );
  await page.click("#new");
  await page.click("#asset-dialog [data-close]");
  await page.reload();
  await page.waitForSelector(phone);
  assert.equal(await page.inputValue("#language"), "zh-CN");
}
runBrowser(
  exercise,
  "Devices OK: inventory, wiring, drag, revisions, file transfers, per-client control, VLAN rehearsal, conflicts, mobile, localization",
).catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
