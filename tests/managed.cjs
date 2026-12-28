// Started by TestManagedBrowser. Only its temporary IPv4 loopback server is allowed.
const assert = require("node:assert/strict");
const { openBrowser, guard } = require("./physical-fixture.cjs");

async function managed(origin) {
  assert.ok(
    process.env.LAB_DEVICE_BROWSER === "1" &&
      /^http:\/\/127\.0\.0\.1:\d+$/.test(origin),
  );
  const browser = await openBrowser();
  try {
    const context = await browser.newContext();
    const errors = await guard(context, origin, true);
    const page = await context.newPage();
    await page.goto(origin + "/devices.html");
    await page.waitForSelector("#health.online");
    const publish = async (expected) => {
      await page.click("#review");
      await page.waitForSelector("#verified:enabled");
      assert.ok(await page.isDisabled("#deploy"));
      assert.match(await page.textContent("#reported"), /P1 → b/);
      await page.check("#verified");
      await page.click("#deploy");
      await page.locator("#review-dialog").waitFor({ state: "hidden" });
      await page.waitForFunction(
        (state) =>
          document.querySelector("#rows tbody tr td:nth-child(4)")
            ?.textContent === state,
        expected,
      );
    };
    await publish("Applied");
    assert.equal(await page.innerText("#sync-state"), "Applied");
    await page.click("#review");
    await page.locator("#review-dialog[open]").waitFor();
    assert.ok(await page.isDisabled("#deploy"));
    await page.click("#review-dialog [data-close]");
    await page.locator('[data-node="phone"]').click();
    await page.click("#detail-buttons a");
    await page.waitForSelector("#health.online");
    await page.click("#preview");
    await page.waitForSelector("#live-run:enabled");
    await page.click("#live-run");
    assert.ok(await page.isDisabled("#confirm-live"));
    assert.match(await page.innerText("#review"), /10\.61\.10\.20/);
    await page.keyboard.press("Escape");
    await page.selectOption("#registered", "");
    await page.click("#preview");
    await page.waitForSelector("#dry-run:enabled");
    assert.ok(await page.isDisabled("#live-run"));

    await page.goto(origin + "/devices.html");
    await page.click('[data-node="ap-1"]');
    await page.click('#detail-buttons [data-action="wire"]');
    await page.selectOption("#scope", "all");
    await page.click("#wire-apply");
    await page.click("#save");
    await page.waitForSelector("#save:disabled");
    await publish("Failed");
    assert.match(await page.innerText("#rows"), /preflight failed/i);
    assert.notEqual(await page.innerText("#sync-state"), "Applied");
    await publish("Applied");

    await page.click('#detail-buttons [data-action="move"]');
    await page.click("#move-preview");
    await page.waitForSelector("#move-check");
    assert.ok(await page.isDisabled("#move-apply"));
    await page.check("#move-verified");
    assert.ok(await page.isEnabled("#move-apply"));
    await page.fill("#move-time", "7");
    assert.ok(await page.isDisabled("#move-apply"));
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}
managed(process.argv[2]).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
