// Exercise only scenarios created by this test. No experiments are launched.
const assert = require("node:assert/strict");
const { randomUUID } = require("node:crypto");

module.exports = async function exerciseScenarios(page, base) {
  const prefix = "ui-" + randomUUID().slice(0, 10) + "-";
  const api = new URL("api/scenarios", base).href;
  const names = ["空白", "预设副本", "自建副本", "草稿", "冲突保留"].map(
    (s) => prefix + s,
  );
  const sel = (id) => page.locator("#" + id);
  const click = (id) => sel(id).click();
  const activeID = () => new URL(page.url()).hash.split("-")[1];
  const ready = async (name) => {
    await page.waitForFunction(
      (label) => document.getElementById("title").textContent === label,
      name,
    );
    assert.match(activeID(), /^[a-f0-9]{16}$/);
    assert.ok(await sel("delete-scene").isVisible());
    return activeID();
  };
  const get = async (id = "") => {
    const r = await page.request.get(api + (id ? "/" + id : ""));
    assert.equal(r.status(), 200);
    return r.json();
  };
  const finish = async (name) => {
    await sel("scene-name").fill(name);
    await click("scene-confirm");
    await sel("scene-dialog").waitFor({ state: "hidden" });
    return ready(name);
  };
  const open = async (id, name) => {
    await page.locator(`[data-scene="${id}"]`).click();
    assert.equal(await ready(name), id);
  };
  const remove = async (id, name) => {
    await open(id, name);
    await click("delete-scene");
    assert.ok((await sel("scene-hint").innerText()).includes(name));
    await click("scene-confirm");
    await sel("scene-dialog").waitFor({ state: "hidden" });
    assert.equal(await page.locator(`[data-scene="${id}"]`).count(), 0);
    assert.equal((await page.request.get(api + "/" + id)).status(), 404);
  };
  const updateLoss = async (p, value) => {
    await p.locator('[data-node="wifi"]').click();
    await p.locator('[name="downlossPct"]').fill(value);
    await p.locator("#save").click();
    await p
      .locator("#dialog:not([open]),#dialog[open] #form-error:not([hidden])")
      .first()
      .waitFor({ state: "attached" });
    if (await p.locator("#dialog").isVisible())
      throw Error(await p.locator("#form-error").innerText());
  };
  const initial = (await get()).map((s) => s.id);
  let old;
  try {
    assert.ok(await sel("delete-scene").isHidden());
    await click("new-scene");
    assert.equal(await sel("scene-duration").inputValue(), "30000");
    await sel("scene-duration").fill("21000");
    await sel("scene-seed").fill("88");
    const clean = await finish(names[0]);
    const source = (await get(clean)).scenario;
    assert.equal(source.seed, 88);
    assert.equal(source.durationMs, 21000);
    assert.equal(source.peers.length, 2);
    assert.deepEqual(source.timeline, []);
    await page.reload();
    assert.equal(await ready(names[0]), clean);
    await click("new-scene");
    await sel("scene-name").fill(names[0]);
    await click("scene-confirm");
    await sel("scene-error").waitFor();
    assert.match(await sel("scene-error").innerText(), /同名/);
    await click("scene-cancel");
    await click("delete-scene");
    await click("scene-cancel");
    assert.deepEqual((await get(clean)).scenario, source);

    await page.locator('[data-preset="0"]').click();
    await click("copy-scene");
    const first = await finish(names[1]);
    const firstPlan = (await get(first)).scenario;
    assert.equal(firstPlan.timeline[0].down.lossPct, 3);
    await updateLoss(page, "7.5");
    assert.equal((await get(first)).scenario.timeline[0].down.lossPct, 7.5);
    await click("copy-scene");
    const copy = await finish(names[2]);
    assert.notEqual(first, copy);
    await page.screenshot({ path: ".tmp/scenarios.png" });
    assert.equal((await get(copy)).scenario.timeline[0].down.lossPct, 7.5);
    old = await page.context().newPage();
    old.setDefaultTimeout(9000);
    await old.goto(page.url());
    await old.locator("#delete-scene").waitFor();
    await updateLoss(page, "8");
    await updateLoss(old, "9");
    assert.match(await old.locator("#notice").innerText(), /其他窗口/);
    assert.ok(await old.locator("#save-scene").isVisible());
    await old.locator("#copy-scene").click();
    await old.locator("#scene-name").fill(names[4]);
    await old.locator("#scene-confirm").click();
    await old.locator("#scene-dialog").waitFor({ state: "hidden" });
    const conflict = new URL(old.url()).hash.split("-")[1];
    assert.equal((await get(conflict)).scenario.timeline[0].down.lossPct, 9);
    assert.equal((await get(copy)).scenario.timeline[0].down.lossPct, 8);
    assert.equal((await get(first)).scenario.timeline[0].down.lossPct, 7.5);
    await old.close();
    old = null;

    await page.locator('[data-preset="0"]').click();
    await updateLoss(page, "4");
    await click("save-scene");
    const draft = await finish(names[3]);
    assert.equal((await get(draft)).scenario.timeline[0].down.lossPct, 4);
    await page.locator('[data-preset="0"]').click();
    assert.match(await sel("timeline").innerText(), /丢包 3%/);
    await click("refresh-scenes");
    await page.locator(`[data-scene="${conflict}"]`).waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    await open(clean, names[0]);
    await click("copy-scene");
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      390,
    );
    assert.ok(
      await sel("scene-dialog").evaluate(
        (el) => el.scrollWidth <= el.clientWidth,
      ),
    );
    await click("scene-cancel");
    await page.setViewportSize({ width: 1440, height: 980 });
    for (const [i, id] of [clean, first, copy, draft, conflict].entries())
      await remove(id, names[i]);
    assert.deepEqual(
      (await get()).map((s) => s.id),
      initial,
    );
    console.log(
      "Scenarios OK: new, copy, save, reload, two-tab conflict, delete and cleanup",
    );
  } finally {
    if (old) await old.close();
    for (const item of await get()) {
      if (!names.includes(item.name) || initial.includes(item.id)) continue;
      const r = await page.request.post(api + "/" + item.id + "/delete", {
        headers: { "X-Lab": "1" },
        data: { revision: item.revision },
      });
      assert.equal(r.status(), 200, "temporary scenario cleanup");
    }
  }
};
