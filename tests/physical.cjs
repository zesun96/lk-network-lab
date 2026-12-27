// Run with node tests/physical.cjs. LAB_BIN and LAB_BROWSER override local executables.
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const net = require("node:net");
const os = require("node:os");
const path = require("node:path");
const { setTimeout: pause } = require("node:timers/promises");
const { chromium } = require(
  require.resolve("playwright", {
    paths: [__dirname, path.resolve(__dirname, "../../client-sdk-js")],
  }),
);

async function loopback() {
  const socket = net.createServer();
  socket.listen(0, "127.0.0.1");
  await once(socket, "listening");
  const addr = "127.0.0.1:" + socket.address().port;
  socket.close();
  await once(socket, "close");
  return addr;
}

async function exercise(context, origin) {
  const errors = [];
  context.setDefaultTimeout(6500);
  context.on("page", (p) => p.on("pageerror", (e) => errors.push(String(e))));
  await context.route("**/*", (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (
      url.origin !== origin ||
      url.pathname === "/api/run" ||
      (url.pathname === "/api/physical/run" &&
        request.postDataJSON().live !== false)
    ) {
      errors.push("Unexpected request " + url.pathname);
      return route.abort();
    }
    return route.continue();
  });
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
  assert.deepEqual(errors, []);
}

async function main() {
  const bin = path.resolve(
    process.env.LAB_BIN ||
      path.join(
        __dirname,
        "../bin",
        process.platform === "win32" ? "lab.exe" : "lab",
      ),
  );
  fs.accessSync(bin, fs.constants.X_OK);
  const addr = await loopback();
  const origin = "http://" + addr;
  const state = fs.mkdtempSync(path.join(os.tmpdir(), "lab-physical-"));
  // serve validates runner paths at startup. Rehearsals never launch the runner.
  const lab = spawn(
    bin,
    [
      "serve",
      "-addr",
      addr,
      "-state",
      state,
      "-sfu",
      bin,
      "-browser",
      process.execPath,
      "-session",
      __filename,
    ],
    { windowsHide: true, stdio: "inherit" },
  );
  const closed = new Promise((resolve) => lab.once("close", resolve));
  let browser;
  try {
    await once(lab, "spawn");
    for (let i = 0; ; i++) {
      assert.equal(lab.exitCode, null, "Lab exited during startup");
      if (
        await fetch(origin + "/api/physical/status")
          .then((r) => r.ok)
          .catch(() => false)
      )
        break;
      assert.ok(i < 60, "Lab startup timed out");
      await pause(100);
    }
    const options = process.env.LAB_BROWSER
      ? { executablePath: process.env.LAB_BROWSER }
      : fs.existsSync(chromium.executablePath())
        ? {}
        : { channel: "chrome" };
    browser = await chromium.launch({ headless: true, ...options });
    await exercise(await browser.newContext({ locale: "zh-CN" }), origin);
    console.log(
      "Physical network OK: en/zh-CN, topology, trace import, draft, preview, rehearsal, stop, history, replay, live disabled",
    );
  } finally {
    lab.kill();
    await closed;
    try {
      if (browser) await browser.close();
    } finally {
      fs.rmSync(state, { recursive: true, force: true, maxRetries: 3 });
    }
  }
}
main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
