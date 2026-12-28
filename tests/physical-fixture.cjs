// Each browser test uses a fresh loopback controller without physical equipment.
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

async function guard(context, origin, allowTestPolicy = false) {
  const errors = [];
  context.setDefaultTimeout(6500);
  context.on("page", (p) => p.on("pageerror", (e) => errors.push(String(e))));
  await context.route("**/*", (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (
      url.origin !== origin ||
      url.pathname === "/api/run" ||
      (!allowTestPolicy && url.pathname === "/api/physical/network/publish") ||
      (["/api/physical/run", "/api/physical/switch/run"].includes(
        url.pathname,
      ) &&
        request.postDataJSON().live !== false)
    ) {
      errors.push("Unexpected request " + url.pathname);
      return route.abort();
    }
    return route.continue();
  });
  return errors;
}

async function runBrowser(exercise, result) {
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
    {
      windowsHide: true,
      stdio: "inherit",
      env: { ...process.env, LK_LAB_GATEWAY_DIR: "" },
    },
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
    browser = await openBrowser();
    const context = await browser.newContext({ locale: "zh-CN" });
    const errors = await guard(context, origin);
    await exercise(context, origin);
    assert.deepEqual(errors, []);
    console.log(result);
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

function openBrowser() {
  const options = process.env.LAB_BROWSER
    ? { executablePath: process.env.LAB_BROWSER }
    : fs.existsSync(chromium.executablePath())
      ? {}
      : { channel: "chrome" };
  return chromium.launch({ headless: true, ...options });
}
module.exports = runBrowser;
module.exports.openBrowser = openBrowser;
module.exports.guard = guard;
