// Run with node tests/physical.cjs. LAB_BIN and LAB_BROWSER override local executables.
const assert = require("node:assert/strict");
const path = require("node:path");
const runBrowser = require("./physical-fixture.cjs");

async function exercise(context, origin) {
  const editor = await context.newPage();
  await editor.goto(origin);
  await editor.locator("#map .network").waitFor();
  const open = async (selector) => {
    const popup = editor.waitForEvent("popup");
    await editor.click(selector);
    return popup;
  };
  const preview = async (page, delay) => {
    await page.click("#preview");
    await page.locator("#dry-run:enabled").waitFor();
    assert.ok(await page.isDisabled("#live-run"));
    assert.ok((await page.innerText("#compiled")).includes(delay));
  };
  const network = await open("#physical");
  await network.locator("#health.offline").waitFor();
  assert.equal(await network.innerText("h1"), "Physical network");
  await preview(network, "65 ms");
  await network.selectOption("#language", "zh-CN");
  assert.equal(await network.innerText("h1"), "物理网络");
  await network.setViewportSize({ width: 390, height: 844 });
  assert.equal(
    await network.evaluate(() => document.documentElement.scrollWidth),
    390,
  );
  await network.click('[data-id="b"]');
  assert.equal(await network.inputValue("#target"), "b");
  assert.ok(await network.isDisabled("#dry-run"));
  await network.click("#edit-topology");
  await network.fill("#gateway", "Dedicated gateway");
  await network.click("#topology-save");
  await network.getByText("Dedicated gateway", { exact: true }).waitFor();
  await network.reload();
  await network.getByText("Dedicated gateway", { exact: true }).waitFor();
  await network.setInputFiles(
    "#file",
    path.resolve(__dirname, "../examples/network-trace.json"),
  );
  await network.waitForFunction(
    () => document.querySelector("#source")?.value === "import",
  );
  await preview(network, "ms");
  assert.ok((await network.locator("#compiled tbody tr").count()) > 1);
  await network.close();

  // A distinct unsaved delay verifies that the editor transferred the draft.
  await editor.selectOption("#language", "zh-CN");
  await editor.click("#json");
  const draft = JSON.parse(await editor.inputValue('[name="json"]'));
  draft.timeline[0].down.delayMs = 83;
  await editor.fill('[name="json"]', JSON.stringify(draft));
  await editor.click("#save");
  await editor.locator("#dialog").waitFor({ state: "hidden" });
  const page = await open("#send-physical");
  await page.waitForFunction(
    () => document.querySelector("#source")?.value === "import",
  );
  assert.equal(await page.inputValue("#language"), "zh-CN");
  assert.equal(await page.inputValue("#link"), "wifi");
  await page.fill("#join", "test-83");
  await preview(page, "83 ms");
  await page.click("#dry-run");
  await page.locator("#active").waitFor();
  assert.equal(await page.innerText("#active-type"), "演练");
  await page.click("#stop");
  await page.click("#runs button");
  await page.locator("#report-dialog[open]").waitFor();
  const details = await page.innerText("#details");
  for (const text of ["已停止", "test-83", "83 ms"])
    assert.ok(details.includes(text), text);
  await page.click("#reload");
  assert.ok(await page.isDisabled("#dry-run"));
  await preview(page, "83 ms");
}

runBrowser(
  exercise,
  "Physical network OK: en/zh-CN, topology, trace import, draft, preview, rehearsal, stop, history, replay, live disabled",
).catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
