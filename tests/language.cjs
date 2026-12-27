// Exercise both QA views with synthetic data. No requests leave this browser.
const assert = require("node:assert/strict");
const path = require("node:path");
const { chromium } = require("../../client-sdk-js/node_modules/playwright");

const origin = "https://qa.invalid";
const assets = {
  "/": "internal/qa/web/index.html",
  "/admin": "internal/qa/web/admin.html",
  "/qa.js": "dist/qa.js",
  "/qa.css": "internal/qa/web/qa.css",
  "/operator.js": "internal/qa/web/operator.js",
  "/ui/portal.js": "internal/ui/portal.js",
  "/ui/language.js": "internal/ui/language.js",
};
const seat = {
  name: "测试员 01",
  id: "qa1",
  room: "网络实验室",
  role: "duplex",
  mode: "relay",
  expires: Math.floor(Date.now() / 1000) + 5000,
};

async function checkLauncher(browser) {
  const fs = require("node:fs");
  const rememberLanguage = require("../scripts/launch-language.cjs");
  const file = path.join(
    require("node:os").tmpdir(),
    "lk-language-" + require("node:crypto").randomUUID(),
  );
  const site = "https://trusted.invalid";
  const open = async () => {
    const p = await browser.newPage();
    await rememberLanguage(p, site, file);
    await p.route("**/*", (r) =>
      r.fulfill({ contentType: "text/html", body: "<title>Fixture</title>" }),
    );
    await p.goto(site);
    return p;
  };
  const read = (p) => p.evaluate(() => localStorage.getItem("lk.ui.language"));
  const choose = (p, value) =>
    p.evaluate((v) => localStorage.setItem("lk.ui.language", v), value);
  try {
    const first = await open();
    assert.equal(await read(first), null);
    await choose(first, "zh-CN");
    await first.evaluate(() => localStorage.setItem("other", "private"));
    await first.close();
    assert.equal(fs.readFileSync(file, "utf8"), "zh-CN");
    const next = await open();
    assert.equal(await read(next), "zh-CN");
    await next.goto("https://unrelated.invalid");
    assert.equal(await read(next), null);
    await choose(next, "en");
    await next.goto(site);
    await choose(next, "unknown");
    assert.equal(fs.readFileSync(file, "utf8"), "zh-CN");
    await choose(next, "en");
    await next.close();
    assert.equal(fs.readFileSync(file, "utf8"), "en");
  } finally {
    if (fs.existsSync(file)) fs.unlinkSync(file);
  }
}

(async () => {
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  const failures = [];
  try {
    await checkLauncher(browser);
    const page = await browser.newPage({ locale: "zh-CN" });
    page.setDefaultTimeout(5500);
    page.on("pageerror", (e) => failures.push(e.message));
    let authorized = false;
    await page.route("**/*", (route) => {
      const req = route.request();
      const u = new URL(req.url());
      if (u.origin !== origin || req.method() !== "GET") {
        failures.push(req.method() + " " + u.pathname);
        return route.abort();
      }
      const file = assets[u.pathname];
      if (file) return route.fulfill({ path: path.resolve(file) });
      if (u.pathname === "/healthz")
        return route.fulfill({ json: { operator: true } });
      if (u.pathname === "/qa/me")
        return authorized
          ? route.fulfill({ json: { seat, calls: [] } })
          : route.fulfill({ status: 401, json: { error: "sign in" } });
      if (u.pathname === "/qa/overview")
        return route.fulfill({
          json: { seats: [seat], calls: [], jobs: [], trials: [], events: [] },
        });
      if (u.pathname === "/lab/api/catalog")
        return route.fulfill({
          json: { presets: [{ name: "Burst loss and recovery" }] },
        });
      return route.fulfill({ status: 404 });
    });
    const language = page.locator("#language");
    const checkWidth = async () => {
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 870 });
        assert.equal(
          await page.evaluate(() => document.documentElement.scrollWidth),
          width,
        );
      }
    };
    await page.goto(origin);
    await page.waitForSelector("#login:not([hidden])");
    assert.equal(await language.inputValue(), "en");
    await page.fill("#name", seat.name);
    await page.fill("#code", "fixture");
    await language.selectOption("zh-CN");
    assert.match(await page.title(), /通话测试/);
    assert.equal(await page.inputValue("#name"), seat.name);
    assert.equal(await page.inputValue("#code"), "fixture");
    await checkWidth();
    authorized = true;
    await page.reload();
    await page.waitForSelector("#join");
    assert.equal(await language.inputValue(), "zh-CN");
    assert.equal(await page.innerText("#roomtitle"), seat.room);
    await language.selectOption("en");
    assert.match(await page.innerText("#role"), /Two-way call/);
    assert.equal(await page.innerText("#roomtitle"), seat.room);
    await checkWidth();
    await page.goto(origin + "/admin");
    await page.waitForSelector("#people tr");
    assert.equal(await language.inputValue(), "en");
    assert.match(await page.innerText("#people"), /测试员 01/);
    await page.click("[data-tab=load]");
    const count = page.locator("#loadfields input[name=rooms]");
    await count.fill("27");
    await language.selectOption("zh-CN");
    assert.equal(await count.inputValue(), "27");
    assert.match(await page.innerText("#loadfields"), /房间数/);
    assert.match(await page.innerText("#estimate"), /54 名用户/);
    await page.click("[data-tab=kernel]");
    assert.match(await page.innerText("#scenarios"), /突发丢包/);
    await language.selectOption("en");
    assert.match(await page.innerText("#scenarios"), /Burst loss/);
    await checkWidth();
    await page.click("[data-tab=members]");
    await checkWidth();
    assert.match(await page.innerText("#people"), /测试员 01/);
    assert.deepEqual(failures, []);
    console.log(
      "PASS tester, operator, English and Chinese, draft preservation, no outbound requests",
    );
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
