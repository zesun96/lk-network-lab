// Opt-in integration tests against your own QA instance. Pin its verified TLS key
// in a fresh headless Chromium profile without changing the OS trust store.
const assert = require("node:assert/strict");
const fs = require("node:fs"),
  path = require("node:path"),
  https = require("node:https"),
  crypto = require("node:crypto");
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const root = path.resolve(__dirname, "..");
const target = new URL(process.env.QA_URL || "https://192.168.3.147:9443");
assert.equal(target.protocol, "https:");
const ca = fs.readFileSync(
  process.env.QA_CA || path.join(root, "state/access/qa-ca.crt"),
);
const key = fs
  .readFileSync(
    process.env.QA_ACCESS ||
      path.join(root, "state/access/private/operator.env"),
    "utf8",
  )
  .trim()
  .replace(/^QA_OPERATOR_SECRET=/, "");
const origin = target.origin;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let cookie = "",
  pin;
async function api(endpoint, body, admin = true, expected = 200) {
  for (let i = 0; ; i++) {
    try {
      return await request(endpoint, body, admin, expected);
    } catch (e) {
      if (
        (body && endpoint !== "/qa/login") ||
        i >= 3 ||
        (!["ETIMEDOUT", "ECONNRESET", "EPIPE"].includes(e.code) &&
          e.message !== "QA timeout")
      )
        throw e;
      await sleep(350 + 200 * i);
    }
  }
}
async function request(endpoint, body, admin, expected) {
  return new Promise((resolve, reject) => {
    const req = https.request(
      origin + endpoint,
      {
        ca,
        method: body ? "POST" : "GET",
        headers: {
          "Content-Type": "application/json",
          Cookie: admin ? cookie : "",
          ...(endpoint.startsWith("/lab/") ? { "X-Lab": "1" } : {}),
        },
      },
      (res) => {
        if (!pin) {
          const cert = new crypto.X509Certificate(
            res.socket.getPeerCertificate().raw,
          );
          pin = crypto
            .createHash("sha256")
            .update(cert.publicKey.export({ format: "der", type: "spki" }))
            .digest("base64");
        }
        if (endpoint === "/qa/login" && admin)
          cookie = res.headers["set-cookie"]?.[0].split(";")[0] || "";
        let data = "";
        res.on("error", reject);
        res.on("data", (b) => (data += b));
        res.on("end", () => {
          if (res.statusCode !== expected) {
            let reason = "";
            if (endpoint === "/qa/control") {
              try {
                reason = JSON.parse(data).error || "";
              } catch {}
            }
            reject(
              Error(
                endpoint.split("?")[0] +
                  " returned " +
                  res.statusCode +
                  " " +
                  reason,
              ),
            );
            return;
          }
          try {
            resolve(JSON.parse(data));
          } catch {
            resolve(null);
          }
        });
      },
    );
    req.on("error", reject);
    req.setTimeout(10000, () => req.destroy(Error("QA timeout")));
    if (body) req.write(JSON.stringify(body));
    req.end();
  });
}
async function init() {
  const health = await api("/healthz");
  assert.ok(health.qa && health.operator && !health.admin);
  await api("/api/report", null, false, 403);
  await api("/qa/overview", null, false, 403);
  await api("/qa/login", { admin: true, code: key });
  assert.ok(cookie.length > 20);
  const info = await api("/qa/overview");
  console.log(
    "QA ready",
    info.calls.length,
    "current calls",
    info.jobs?.length || 0,
    "jobs",
  );
}
async function runTask(kind, options) {
  const j = await api("/qa/task", { kind, ...options }, true, 202);
  try {
    let last = "";
    const p = options.load;
    const timeoutMs =
      (p
        ? p.seconds + Math.ceil((p.rooms * p.peers) / p.rate)
        : options.kernel.scenario.durationMs / 1000) *
        1000 +
      175000;
    const stop = Date.now() + timeoutMs;
    for (let i = 0; Date.now() < stop; i++) {
      const t = await api("/qa/job?id=" + j.id);
      if (t.stage !== last || i % 10 === 0)
        console.log(j.id, t.stage, t.load?.active, t.load?.recentEdges);
      last = t.stage;
      if (t.end) {
        console.log(
          "final",
          t.stage,
          t.error || "",
          t.result?.released,
          t.result?.sfuSamples,
        );
        if (t.load)
          console.log(
            "history",
            t.history?.length,
            "cpu samples",
            Object.keys(t.history?.at(-1)?.services || {}).length,
            "checked",
            t.load.observed?.length,
          );
        if (t.load)
          console.log(
            "joined, active, server, received, rooms, observed, peers",
            t.load.joined,
            t.load.active,
            t.load.serverActive,
            t.load.recentEdges,
            t.load.roomCount,
            t.load.observerRooms,
            t.load.observerPeers,
          );
        if (t.result) {
          console.log(
            "windows",
            t.result.windows?.length,
            "gaps",
            t.result.windows?.at(-1)?.clients.map((c) => c.maxGapMs),
            "RTX",
            t.result.rtx,
            "nacks",
            t.result.nacks,
          );
          console.log(
            "mapped",
            t.result.mappings?.map((m) => [m.peer, m.path, m.packets]),
          );
          assert.ok(t.result.released);
        }
        assert.equal(t.stage, "passed");
        if (kind === "load") {
          console.log(
            "collector samples, rows, pending peak, errors",
            t.pressure?.samples,
            t.pressure?.rows,
            t.pressure?.peakPendingRows,
            t.pressure?.storageErrors,
          );
          assert.ok(t.pressure?.samples > 0 && !t.pressure.stopReason);
          assert.ok(t.load.released);
          assert.equal(t.load.observerRooms, t.load.plan.rooms);
          assert.equal(t.load.observerPartial, false);
        }
        return t;
      }
      await sleep(1200);
    }
    throw Error("Task timeout");
  } finally {
    const t = await api("/qa/job?id=" + j.id);
    if (!t.end) await api("/qa/cancel", { id: j.id });
  }
}
async function device(page, probes) {
  const { spawn } = require("node:child_process");
  const profile = await page.evaluate(async () => {
    const r = await fetch("/qa/device", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    if (!r.ok) throw Error("tunnel profile request failed");
    return r.text();
  });
  assert.ok(
    profile.includes("AllowedIPs = 10.78.0.1/32") &&
      !profile.includes("0.0.0.0/0"),
  );
  const child = spawn(
    process.env.QA_PROBE ||
      path.join(
        root,
        "bin",
        process.platform === "win32" ? "qa-probe.exe" : "qa-probe",
      ),
    [],
    { windowsHide: true, stdio: ["pipe", "pipe", "ignore"] },
  );
  probes.push(child);
  const ice = await new Promise((resolve, reject) => {
    const timer = setTimeout(
      () => reject(Error("device probe timeout")),
      15000,
    );
    child.on("error", reject);
    child.on("exit", (n) => {
      clearTimeout(timer);
      reject(Error("device probe exit " + n));
    });
    child.stdout.once("data", (b) => {
      clearTimeout(timer);
      try {
        resolve(JSON.parse(b.toString()));
      } catch {
        reject(Error("probe response invalid"));
      }
    });
    child.stdin.write(
      JSON.stringify({ profile, endpoint: target.hostname + ":15427" }) + "\n",
    );
  });
  await page.evaluate((ice) => {
    const send = window.fetch.bind(window);
    window.fetch = async (input, opts) => {
      const res = await send(input, opts);
      if (input !== "/qa/join" || !res.ok) return res;
      const data = await res.json();
      return new Response(JSON.stringify({ ...data, ice }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };
  }, ice);
}
async function offlineWindow(page, call, control) {
  const ids = new Set(),
    retried = new Set();
  let denied = 0;
  let accepted = 0;
  let ack = 0;
  const read = (r) => {
    try {
      return r
        .request()
        .postDataJSON()
        .map((x) => x.id)
        .filter(Boolean);
    } catch {
      return [];
    }
  };
  page.on("response", (r) => {
    if (!r.url().endsWith("/api/ingest")) return;
    if (r.status() === 503) {
      denied++;
      for (const id of read(r)) ids.add(id);
    }
    if (r.status() === 204) {
      ack++;
      for (const id of read(r)) if (ids.has(id)) retried.add(id);
    }
  });
  await api("/qa/control", {
    joinId: call.joinId,
    name: "offline",
    seconds: 30,
  });
  await sleep(2400);
  await page.click("#mark");
  await page.click("#flush");
  await sleep(3000);
  const info = await api("/qa/overview");
  const c = info.calls.find((x) => x.user === call.user),
    other = info.calls.find((x) => x.user === control.user);
  assert.ok(c?.signalBlocked && c.down.blocked > 0 && !c.signaling);
  assert.ok(other.signaling && other.down.blocked === 0);
  const queued = Number(await page.locator("#queued").innerText());
  assert.ok(queued > 0 && denied > 0);
  console.log(
    "offline",
    queued,
    "queued",
    denied,
    "refused batches",
    ids.size,
    "distinct events",
  );
  await sleep(25500);
  for (let i = 0; i < 15; i++) {
    await page.click("#flush").catch(() => {});
    await sleep(1100);
    accepted = Number(await page.locator("#queued").innerText());
    if (retried.size === ids.size && ack > 0 && accepted < 8) break;
  }
  console.log(
    "restored",
    accepted,
    "pending",
    ack,
    "acknowledged batches",
    retried.size,
    "redelivered ids",
  );
  assert.ok(ack > 0 && ids.size > 0);
  assert.equal(ids.size, retried.size);
  assert.equal(await page.locator("#loss").innerText(), "0 / 0");
  const next = (await api("/qa/overview")).calls.find(
    (x) => x.user === call.user,
  );
  if (next) assert.equal(next.signalBlocked, false);
  await page.waitForFunction(
    () =>
      ["已恢复", "已连接", "已离会"].includes(
        document.querySelector("#state").textContent,
      ),
    null,
    { timeout: 45000 },
  );
  const result = (await api("/qa/overview")).calls.find(
    (x) => x.user === call.user,
  );
  console.log(
    "connection after outage",
    await page.locator("#state").innerText(),
    result?.verified,
    result?.signaling,
  );
  assert.ok(result?.signaling);
  const rtp = result.down.packets;
  await sleep(2700);
  const post = (await api("/qa/overview")).calls.find(
    (x) => x.user === call.user,
  );
  console.log("media after recovery", post.down.packets - rtp, "new packets");
  assert.ok(post.verified && post.down.packets - rtp > 10);
}
async function sdkTest(browser, room) {
  const { build } = require("../../lk-media-observer/node_modules/esbuild");
  const bundle = await build({
    entryPoints: [path.join(root, "tests/qa-sdk.js")],
    format: "iife",
    bundle: true,
    minify: true,
    write: false,
    target: "es2022",
    platform: "browser",
    alias: {
      observer: path.resolve(root, "../lk-media-observer/sdk/dist"),
      "livekit-client": path.resolve(
        root,
        "../client-sdk-js/dist/livekit-client.esm.mjs",
      ),
    },
    define: { "process.env.NODE_ENV": '"production"' },
  });
  const test = await browser.newPage();
  try {
    const invite = await api("/qa/invite", {
      room,
      seats: 1,
      minutes: 15,
      mode: "relay",
      role: "subscriber",
    });
    const network = await test.context().newCDPSession(test);
    await network.send("Network.enable");
    network.on("Network.webSocketHandshakeResponseReceived", (e) =>
      console.log("SDK WebSocket response", e.response.status),
    );
    network.on("Network.webSocketFrameError", () =>
      console.log("SDK WebSocket frame error"),
    );
    test.on("response", (r) => {
      const a = new URL(r.url()).pathname;
      if (a.startsWith("/qa/") || a.startsWith("/s/"))
        console.log("SDK", a.startsWith("/s/") ? "signaling" : a, r.status());
    });
    await test.route(origin + "/qa.js", (route) =>
      route.fulfill({
        status: 200,
        contentType: "text/javascript",
        body: bundle.outputFiles[0].text,
      }),
    );
    await test.goto(origin + "/", { waitUntil: "commit", timeout: 40000 });
    await test.waitForFunction(() => !!window.adapterTest, null, {
      timeout: 30000,
    });
    console.log("SDK bundle ready");
    const conn = await test.evaluate(
      (code) => window.adapterTest.connect(code),
      invite.codes[0],
    );
    await test.waitForFunction(
      () =>
        [...document.querySelectorAll("video")].filter(
          (v) => v.videoWidth && v.currentTime > 0,
        ).length === 2,
    );
    await sleep(2600);
    assert.ok(await test.evaluate(() => window.adapterTest.condition()));
    await sleep(4500);
    const result = await test.evaluate(() => window.adapterTest.leave());
    assert.deepEqual(result, {
      user: conn.user,
      pending: 0,
      storageErrors: 0,
      dropped: 0,
    });
    const after = await api("/qa/overview");
    assert.ok(
      after.seats
        .find((s) => s.id === conn.user)
        ?.bindings?.some((b) => b.joinId === conn.join),
    );
    assert.ok(!after.calls.some((s) => s.user === conn.user));
    const run = await api("/qa/run?id=" + invite.runId);
    assert.equal(run.seats.length, 1);
    const user = run.seats[0];
    assert.equal(user.attempts.length, 2);
    assert.equal(user.attempts[0].failure, "connect");
    assert.ok(
      user.attempts[0].end &&
        !user.bindings.some((b) => b.joinId === user.attempts[0].joinId),
    );
    assert.ok(
      user.attempts[1].end &&
        user.attempts[1].joinId === conn.join &&
        !user.attempts[1].failure,
    );
    assert.ok(!JSON.stringify(run).includes("synthetic early join failure"));
    console.log(
      "Early SDK failure and new successful join are separate in the manifest",
    );
    assert.ok(
      after.trials.some(
        (t) =>
          t.joinId === conn.join &&
          t.condition === "delay" &&
          t.reason === "expired",
      ),
    );
    console.log(
      "SDK PASS signed in, received two tracks, applied delay, persisted a mark, resumed and flushed",
    );
  } finally {
    await test.close();
  }
}
async function web(mode) {
  const browser = await chromium.launch({
    channel: "chrome",
    headless: true,
    args: ["--no-proxy-server", "--ignore-certificate-errors-spki-list=" + pin],
  });
  const pages = [],
    ids = [],
    probes = [];
  const room = "qa-e2e-" + crypto.randomBytes(4).toString("hex");
  const errors = [];
  try {
    const admin = await browser.newPage({
      viewport: { width: 1280, height: 820 },
    });
    admin.on("pageerror", (e) => errors.push("admin " + e.name));
    await admin.goto(origin + "/admin?lang=zh-CN", { waitUntil: "commit" });
    await admin.locator("#key").fill(key);
    await admin.locator("#signin button").click();
    await admin.locator("#dashboard").waitFor({ timeout: 30000 });
    await admin.locator('[data-tab="kernel"]').click();
    await admin.waitForFunction(
      () => document.querySelectorAll("#scenarios option").length > 1,
    );
    await admin.selectOption("#scenarios", "1");
    await admin.locator("#compile").click();
    await admin.locator("#topology h3").waitFor();
    const summary = await admin.locator("#topology h3").textContent();
    console.log(summary);
    await admin.locator('[data-tab="members"]').click();
    const invite = await api("/qa/invite", {
      room,
      seats: 2,
      minutes: 15,
      build: "web-e2e",
      mode,
      role: "duplex",
    });
    for (let i = 0; i < 2; i++) {
      const p = await browser.newPage({
        viewport: i
          ? { width: 420, height: 868 }
          : { width: 1280, height: 820 },
      });
      p.setDefaultTimeout(40000);
      pages.push(p);
      p.on("pageerror", (e) => errors.push("tester " + e.name));
      p.on("response", (r) => {
        const path = new URL(r.url()).pathname;
        if (
          r.status() >= 400 &&
          ![
            "/qa/me",
            "/favicon.ico",
            "/api/report",
            "/api/ingest",
            "/qa/trial",
          ].includes(path) &&
          !path.startsWith("/s/")
        )
          console.log(
            "HTTP",
            r.status(),
            path.startsWith("/s/") ? "signaling" : path,
          );
      });
      await p.goto(origin + "/?lang=zh-CN#invite=" + invite.codes[i], {
        waitUntil: "commit",
        timeout: 65000,
      });
      await p.locator("#name").fill("QA " + i);
      await p.locator("#signin button").click();
      await p.locator("#room").waitFor();
      if (mode === "vpn") await device(p, probes);
      await p.locator("#join").click();
      await p.waitForFunction(
        () => document.querySelector("#state").textContent === "已连接",
        null,
        { timeout: 45000 },
      );
      const user = await p.evaluate(async () => {
        const d = await fetch("/qa/me").then((r) => r.json());
        return d.seat.id;
      });
      ids.push(user);
      assert.equal(
        await p.evaluate(async () => (await fetch("/api/report")).status),
        403,
      );
      console.log("Connected", i + 1);
    }
    for (const p of pages) {
      await p.waitForFunction(
        () =>
          [...document.querySelectorAll("video")].filter(
            (v) => v.videoWidth && v.currentTime > 0,
          ).length >= 2,
      );
      assert.ok(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth + 1,
        ),
      );
    }
    await sleep(3400);
    let info = await api("/qa/overview");
    const calls = info.calls.filter((c) => ids.includes(c.user));
    assert.equal(calls.length, 2);
    console.log(
      "verified",
      calls.map((c) => c.verified),
    );
    if (mode !== "direct") {
      assert.ok(calls.every((c) => c.verified));
      if (mode === "vpn")
        assert.ok(calls.every((c) => c.transport === "WireGuard UDP"));
      const v = pages[1];
      await v.selectOption("#condition", "media");
      await v.fill("#duration", "4");
      await v.click("#start");
      await v.waitForFunction(() =>
        document.querySelector("#profile").textContent.includes("隔离"),
      );
      await sleep(3200);
      info = await api("/qa/overview");
      assert.ok(info.calls.find((c) => c.user === ids[1]).down.blocked > 0);
      assert.equal(info.calls.find((c) => c.user === ids[0]).down.blocked, 0);
      await v.click("#reset");
      await v.waitForFunction(() =>
        document.querySelector("#profile").textContent.includes("正常"),
      );
    }
    if (process.argv.includes("shared")) {
      assert.equal(mode, "group");
      const joinId = calls[0].joinId;
      await api("/qa/control", {
        joinId,
        name: "media",
        shared: true,
        seconds: 6,
      });
      await sleep(3000);
      const targeted = (await api("/qa/overview")).calls.filter((c) =>
        ids.includes(c.user),
      );
      assert.equal(targeted.length, 2);
      const blocked = targeted[0].sharedDown.blocked;
      assert.ok(
        blocked > 0 &&
          targeted.every(
            (c) => c.network === "media" && c.sharedDown.blocked === blocked,
          ),
      );
      await sleep(4100);
      const reset = (await api("/qa/overview")).calls.filter((c) =>
        ids.includes(c.user),
      );
      assert.ok(
        reset.length === 2 && reset.every((c) => c.network === "clean"),
      );
      console.log("Shared group restored", blocked, "drops");
    }
    if (process.argv.includes("retry")) {
      const first = (await api("/qa/overview")).trials.find(
        (t) => t.room === room && t.condition === "media" && !t.shared,
      );
      assert.ok(first && first.blocked > 0 && first.end > 0);
      const old = await api("/qa/trial?id=" + first.id);
      assert.equal(old.recipe.name, "media");
      assert.ok(old.appliedMs?.length === 1);
      assert.equal(
        await pages[1].evaluate(
          async (id) => (await fetch("/qa/trial?id=" + id)).status,
          first.id,
        ),
        403,
      );
      const joinId = calls.find((c) => c.user === ids[0]).joinId;
      await admin.locator('[data-tab="timeline"]').click();
      await admin.locator("#retryTarget").selectOption(joinId);
      const row = admin
        .locator("#trials tr")
        .filter({ hasText: room })
        .filter({ hasText: "下行隔离" })
        .first();
      admin.once("dialog", (dialog) => dialog.accept());
      await row.getByText("重测", { exact: true }).click();
      await sleep(5600);
      const again = (await api("/qa/overview")).trials.find(
        (t) => t.joinId === joinId && t.condition === "media" && !t.shared,
      );
      assert.ok(again && again.blocked > 0 && again.reason === "expired");
      console.log("Replayed", first.blocked, again.blocked, again.reason);
    }
    if (process.argv.includes("background")) {
      assert.ok(mode === "group" || mode === "relay");
      const joinId = calls.find((c) => c.user === ids[1]).joinId;
      const background = runTask("load", {
        load: {
          room,
          rooms: 1,
          peers: 30,
          publishers: 4,
          subscriptions: 4,
          rate: 6,
          seconds: 24,
        },
      });
      const probe = (async () => {
        const mobile = pages[1];
        const count = () =>
          [...document.querySelectorAll("video")].filter(
            (v) => v.videoWidth && v.currentTime > 0,
          ).length;
        try {
          await mobile.waitForFunction(
            () =>
              [...document.querySelectorAll("video")].filter(
                (v) => v.videoWidth && v.currentTime > 0,
              ).length === 6,
            null,
            { timeout: 18000 },
          );
        } catch (err) {
          console.log(
            "videos decoded",
            await mobile.evaluate(count),
            "total",
            await mobile.locator("video").count(),
          );
          throw err;
        }
        console.log("Decoded five remote videos");
        await mobile.selectOption("#layout", "1");
        await mobile.waitForFunction(
          () => document.querySelectorAll("video").length === 2,
        );
        console.log("Single remote video confirmed");
        await mobile.selectOption("#layout", "4");
        await mobile.waitForFunction(
          () =>
            [...document.querySelectorAll("video")].filter(
              (v) => v.videoWidth && v.currentTime > 0,
            ).length === 5,
        );
        console.log(
          "tester received",
          (await mobile.evaluate(count)) - 1,
          "remote videos after switching layouts",
        );
        await api("/qa/control", { joinId, name: "delay", seconds: 6 });
        await sleep(3500);
        const now = (await api("/qa/overview")).calls.filter((c) =>
          ids.includes(c.user),
        );
        assert.equal(now.find((c) => c.joinId === joinId).network, "delay");
        assert.equal(now.find((c) => c.joinId !== joinId).network, "clean");
        await pages[1].click("#mark");
      })();
      const [report, test] = await Promise.allSettled([background, probe]);
      if (report.status === "rejected") throw report.reason;
      if (test.status === "rejected") throw test.reason;
      assert.ok(report.value.load.observerPeers >= 32);
      assert.equal(report.value.load.recentEdges, 116);
      console.log(
        "Joined mixed QA room, ordered subscriptions and isolation verified",
      );
    }
    if (process.argv.includes("offline")) {
      await offlineWindow(
        pages[1],
        calls.find((c) => c.user === ids[1]),
        calls.find((c) => c.user === ids[0]),
      );
    }
    await pages[0].click("#mark");
    await sleep(4100);
    for (const p of pages) await p.click("#flush");
    await sleep(1200);
    info = await api("/qa/overview");
    const seats = info.seats.filter((a) => ids.includes(a.id));
    assert.equal(seats.length, 2);
    assert.ok(seats.every((a) => a.bindings?.length));
    assert.ok(
      invite.runId &&
        seats.every((a) => a.runId === invite.runId && a.build === "web-e2e"),
    );
    const manifest = await api("/qa/run?id=" + invite.runId);
    assert.equal(manifest.seats.length, 2);
    assert.ok(
      manifest.seats.every((a) =>
        a.attempts.some((t) => t.joinId === a.bindings.at(-1).joinId),
      ),
    );
    assert.ok(manifest.incidents?.length);
    assert.ok(
      !/sessionHash|inviteHash|authorization|accessToken/i.test(
        JSON.stringify(manifest),
      ),
    );
    console.log("Run manifest matched two client seats and incident markers");
    const sid = seats[0].bindings[0].room;
    const d = await api("/api/report?room=" + encodeURIComponent(sid));
    console.log(
      "observed",
      d.Rooms?.[0]?.Peers,
      d.Rooms?.[0]?.Clients,
      d.Rooms?.[0]?.Samples,
      d.Edges?.length,
    );
    if (process.argv.includes("offline")) {
      assert.ok(d.Rooms[0].Clients >= 2);
      assert.equal(d.Rooms[0].ClientJoins, 2);
      assert.equal(d.Rooms[0].Sessions, 2);
    } else assert.equal(d.Rooms[0].Clients, 2);
    assert.ok(d.Edges.some((x) => x.Down > 0 && x.Source === "camera"));
    if (process.argv.includes("trace")) {
      const b = seats[1].bindings[0];
      const query = new URLSearchParams({
        room: b.room,
        peer: b.peer,
        from: String(d.Rooms[0].First),
        to: String(d.Rooms[0].Last + 1),
      });
      const trace = await api("/api/replay?" + query);
      const joinId = b.joinId;
      for (let n = 0; n < 32; n++) {
        const call = (await api("/qa/overview")).calls.find(
          (c) => c.joinId === joinId,
        );
        if (call?.verified) break;
        await sleep(900);
      }
      const x = await api("/qa/control", { joinId, trace });
      assert.ok(x.plan?.reference?.points > 0);
      await sleep(1500);
      const start = (await api("/qa/overview")).calls.find(
        (c) => c.joinId === joinId,
      );
      assert.ok(start.network === "replay" && start.applied > 0);
      await api("/qa/control", { joinId, name: "clean" });
      console.log(
        "Trace applied",
        x.plan.reference.points,
        "points",
        x.plan.durationMs,
        "ms",
      );
    }
    if (process.argv.includes("sdk")) await sdkTest(browser, room);
    assert.deepEqual(errors, []);
    console.log("WEB PASS", mode);
  } catch (e) {
    for (const p of pages) {
      const summary = await p
        .evaluate(() =>
          ["state", "message", "profile", "queued", "loss"].map(
            (k) => document.getElementById(k)?.textContent,
          ),
        )
        .catch(() => []);
      console.log("UI", summary);
    }
    console.log("errors", errors);
    throw e;
  } finally {
    for (const p of pages) {
      if (await p.locator("#leave").isVisible())
        await p
          .locator("#leave")
          .click()
          .catch(() => {});
    }
    for (const child of probes) child.stdin.end();
    await browser.close();
    const d = await api("/qa/overview");
    for (const s of d.seats.filter((a) => a.room === room))
      await api("/qa/access", { id: s.id, renew: false });
  }
}
async function main() {
  await init();
  const mode = process.argv[2] || "health";
  if (mode === "idle" || mode === "language") {
    try {
      if (mode === "idle") {
        const info = await api("/qa/overview");
        assert.equal(info.calls.length, 0, "tester in call");
        assert.equal(
          (info.jobs || []).filter((j) => !j.end).length,
          0,
          "job in progress",
        );
        assert.equal(
          (info.trials || []).filter((r) => r.reason === "active").length,
          0,
          "live condition",
        );
        assert.equal(
          (await api("/lab/api/status")).job?.active ?? false,
          false,
        );
        assert.equal((await api("/lab/api/physical/status")).active, null);
        if ((await api("/lab/api/catalog")).pve) {
          const pve = await api("/lab/pve/api/physical/status");
          assert.equal(pve.active, null, "PVE test in progress");
          assert.ok(
            !pve.publishing && !pve.virtual.call && !pve.virtual.starting,
            "PVE busy",
          );
        }
        console.log("QA idle, lab idle, physical gateway idle");
        return;
      }
      const browser = await chromium.launch({
        channel: "chrome",
        headless: true,
        args: [
          "--no-proxy-server",
          "--ignore-certificate-errors-spki-list=" + pin,
        ],
      });
      try {
        const context = await browser.newContext();
        const page = await context.newPage(),
          errors = [];
        page.setDefaultTimeout(10000);
        page.on("pageerror", (e) => errors.push(e.name));
        await page.goto(origin + "/");
        await page.waitForSelector("#login");
        assert.equal(await page.inputValue("#language"), "en");
        await page.selectOption("#language", "zh-CN");
        assert.match(await page.title(), /通话测试/);
        await page.goto(origin + "/admin");
        await page.waitForSelector("#key");
        assert.equal(await page.inputValue("#language"), "zh-CN");
        await page.fill("#key", key);
        await page.click("#signin button");
        await page.waitForSelector("#people tr");
        await page.click("[data-tab=kernel]");
        await page.waitForFunction(
          () => document.querySelector("#scenarios").options.length > 0,
        );
        assert.match(await page.innerText("#scenarios"), /突发丢包/);
        assert.match(await page.textContent("#retryTarget"), /已验证媒体路径/);
        await page.selectOption("#language", "en");
        assert.match(await page.innerText("#scenarios"), /Burst loss/);
        assert.match(
          await page.textContent("#retryTarget"),
          /verified media path/,
        );
        await page.goto(origin + "/observer/#demo");
        await page
          .getByRole("heading", { name: "Product all-hands" })
          .waitFor();
        await page.locator("select.language").selectOption("zh-CN");
        await page.goto(origin + "/lab/");
        await page.waitForSelector("#map .network");
        assert.equal(await page.inputValue("#language"), "zh-CN");
        await page.goto(origin + "/lab/physical.html");
        await page.waitForSelector("#map .choice");
        assert.equal(await page.inputValue("#language"), "zh-CN");
        assert.equal(await page.innerText("h1"), "物理网络");
        await page.click("#preview");
        await page.waitForSelector("#compiled table");
        assert.match(await page.innerText("#compiled"), /65 ms/);
        await page.goto(origin + "/lab/devices.html");
        await page.waitForSelector("#content:visible");
        assert.equal(await page.innerText("h1"), "设备与拓扑");
        await page.click("#review");
        await page.waitForSelector("#review-dialog[open]");
        await page.click("#review-dialog [data-close]");
        await page.selectOption("#language", "en");
        if ((await api("/lab/api/catalog")).pve) {
          await require("./pve.cjs")(page, origin + "/lab/");
        }
        await page.goto(origin + "/admin");
        await page.waitForSelector("#logout");
        assert.equal(await page.inputValue("#language"), "en");
        await page.click("#logout");
        await page.waitForSelector("#key");
        assert.deepEqual(errors, []);
        console.log(
          "PASS HTTPS tester, operator, Observer, lab, physical preview and devices share language",
        );
      } finally {
        await browser.close();
      }
    } finally {
      await api("/qa/logout", {});
    }
    return;
  }
  if (["relay", "group", "direct", "vpn"].includes(mode)) return web(mode);
  if (mode === "pressure") {
    const j = await api(
      "/qa/job?id=" +
        (await api("/qa/overview")).jobs.find(
          (j) => j.task.kind === "load" && j.end,
        ).id,
    );
    const h = j.history || [];
    console.log("pressure", j.pressure);
    console.log(
      "report",
      j.id,
      j.stage,
      j.load.plan,
      "p95",
      j.load.joinP95Ms,
      "first",
      j.load.firstRtpP95Ms,
      "peers",
      j.load.observerPeers,
      "rtp",
      j.load.recentEdges,
      "bytes",
      j.load.bytes,
      "pkts",
      j.load.packets,
    );
    console.log(
      "min free MiB",
      Math.min(...h.map((s) => s.availableMiB)),
      "peak Mbps",
      Math.max(...h.map((s) => s.receivedKbps)) / 1000,
    );
    for (const key of Object.keys(h.at(-1)?.services || {}))
      console.log(
        key,
        "peak MiB",
        Math.max(...h.map((s) => s.services?.[key]?.memoryMiB || 0)),
        "cores",
        Math.max(...h.map((s) => s.services?.[key]?.cpuCores || 0)),
      );
    return;
  }
  if (mode === "admin") {
    fs.mkdirSync(path.join(root, ".tmp"), { recursive: true });
    const browser = await chromium.launch({
      channel: "chrome",
      headless: true,
      args: [
        "--no-proxy-server",
        "--ignore-certificate-errors-spki-list=" + pin,
      ],
    });
    const errors = [];
    try {
      const c = await browser.newContext({
        viewport: { width: 1440, height: 1080 },
      });
      c.on("page", (p) => {
        p.on("pageerror", (e) => errors.push(e.name));
      });
      const p = await c.newPage();
      p.setDefaultTimeout(45000);
      await p.goto(origin + "/admin?lang=zh-CN", { waitUntil: "commit" });
      await p.locator("#key").fill(key);
      await p.locator("#signin button").click();
      await p.locator("#dashboard").waitFor();
      assert.ok(await p.locator("#deviceNetwork").isEnabled());
      await p.locator('[data-tab="load"]').click();
      const job = (await api("/qa/overview")).jobs.find(
        (j) =>
          j.task.kind === "load" &&
          j.stage === "passed" &&
          (process.argv[3] ? j.id === process.argv[3] : j.load.plan.peers >= 2),
      );
      assert.ok(
        job,
        "Run a small QA load test before testing the task report UI",
      );
      await p
        .locator("#tasks tr")
        .filter({ hasText: job.id })
        .getByText("查看")
        .click();
      await p.waitForFunction(
        () => document.querySelectorAll("#detail .plot svg").length >= 4,
      );
      await p.locator("#detail summary").click();
      const tab = c.waitForEvent("page");
      const row = p.locator("#detail a").first();
      const href = await row.getAttribute("href");
      await row.click();
      const report = await tab;
      await report.locator(".kpis").waitFor({ timeout: 45000 });
      const hh = await report.locator(".rooms .active strong").innerText();
      console.log(
        "opened",
        hh,
        await report
          .locator(".kpis")
          .innerText()
          .then((v) => v.split("\n").slice(0, 3).join(" ")),
      );
      if (job.load.plan.room) assert.equal(hh, job.load.plan.room);
      else assert.ok(hh.startsWith("load-" + job.id + "-"));
      assert.ok(new URL(href, origin).searchParams.get("from"));
      assert.equal(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth + 1,
        ),
        true,
      );
      await p
        .locator("#detail")
        .screenshot({ path: path.join(root, ".tmp/qa-task.png") });
      await p.locator('[data-tab="kernel"]').click();
      await p.locator("#scenarios").selectOption("5");
      await p.locator("#compile").click();
      await p.locator("#topology h3").waitFor();
      await p.screenshot({ path: path.join(root, ".tmp/qa-admin.png") });
      await p.setViewportSize({ width: 384, height: 850 });
      assert.ok(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth + 1,
        ),
      );
      assert.deepEqual(errors, []);
    } finally {
      await browser.close();
    }
    console.log("ADMIN PASS");
    return;
  }
  if (mode === "last") {
    const j = await api("/qa/job?id=" + (await api("/qa/overview")).jobs[0].id);
    console.log(
      JSON.stringify({
        stage: j.stage,
        error: j.error,
        load: j.load ? { ...j.load, roomSids: undefined } : undefined,
        links: j.result?.links,
        mappings: j.result?.mappings,
        signalDrops: j.result?.signalDrops,
        windows: j.result?.windows?.length,
        last: j.result?.windows?.at(-1),
        rtx: j.result?.rtx,
        nacks: j.result?.nacks,
        applied: j.result?.applied,
      }).slice(0, 1900),
    );
    return;
  }
  if (mode === "load") {
    const [rooms, peers, publishers, subscriptions, rate, seconds] =
      process.argv.slice(3).map(Number);
    return runTask("load", {
      load: { rooms, peers, publishers, subscriptions, rate, seconds },
    });
  }
  if (mode === "slotstats") {
    const { job } = await api("/lab/api/status");
    const r = await api("/lab/api/runs/" + job.runs[0]);
    console.log(r.warnings, r.quality.viewer);
    console.log(
      r.windows.map((w) => [
        w.atMs,
        w.traffic.links["wifi/down"].scheduledBytes,
        w.traffic.links["wifi/down"].overflow,
        w.clients.find((c) => c.id === "viewer")?.frames,
      ]),
    );
    return;
  }
  if (mode === "slots" || mode === "workflow") {
    let plan;
    if (mode === "workflow") {
      const info = await api("/qa/overview");
      const trial = info.trials.find(
        (r) =>
          r.room.startsWith("qa-e2e-") &&
          r.condition === "media" &&
          r.end &&
          r.blocked > 0 &&
          info.seats.some(
            (s) =>
              s.id === r.user &&
              s.revoked &&
              s.bindings?.some((b) => b.joinId === r.joinId),
          ),
      );
      assert.ok(trial, "Run the relay test first");
      const b = info.seats
        .find((s) => s.id === trial.user)
        .bindings.find((b) => b.joinId === trial.joinId);
      const query = new URLSearchParams({
        room: b.room,
        peer: b.peer,
        from: String(trial.started - 6500),
        to: String(trial.end + 7500),
      });
      const trace = await api("/api/replay?" + query);
      assert.equal(trace.format, "lk-trace-v1");
      assert.ok(!trace.partial && trace.rows.length > 0);
      plan = await api("/lab/api/derive", { trace });
      assert.ok(plan.reference.points > 0);
      assert.ok(!JSON.stringify(plan).includes(b.peer));
      console.log(
        "Derived from actual browser traffic",
        plan.reference.points,
        "samples",
        plan.timeline.length,
        "steps",
        plan.durationMs,
        "ms",
      );
    } else {
      const { execFileSync } = require("node:child_process");
      plan = JSON.parse(
        execFileSync(
          process.env.QA_LAB_CLI ||
            path.join(
              root,
              "bin",
              process.platform === "win32" ? "lab.exe" : "lab",
            ),
          [
            "slots",
            "-up",
            "examples/uplink.trace",
            "-down",
            "examples/downlink.trace",
            "-period-ms",
            "1000",
          ],
          { cwd: root, windowsHide: true, encoding: "utf8" },
        ),
      );
      plan.timeline.push({
        atMs: plan.durationMs,
        link: "wifi",
        up: {},
        down: {},
      });
      plan.durationMs += 10000;
    }
    const active = await api(
      "/lab/api/run",
      { scenario: plan, repeat: 1, compare: false },
      true,
      202,
    );
    for (let i = 0; i < 180; i++) {
      const { job } = await api("/lab/api/status");
      assert.equal(job.id, active.id);
      if (job.active) {
        await sleep(1000);
        continue;
      }
      if (job.error) throw Error(job.error);
      assert.equal(job.runs.length, 1);
      const r = await api("/lab/api/runs/" + job.runs[0]);
      const sent = r.windows.reduce(
        (n, w) => n + (w.traffic?.links?.["wifi/down"]?.scheduledBytes || 0),
        0,
      );
      console.log(
        mode,
        r.id,
        r.fingerprint,
        sent,
        r.quality?.viewer?.flowingAtEnd,
        r.windows.length,
      );
      if (mode === "workflow") {
        assert.ok(r.fingerprint && r.windows.length > 5 && r.quality.viewer);
        console.log(
          "Replay completed",
          r.quality.viewer.maxFrameGapMs,
          "ms peak frame gap",
        );
      } else assert.ok(r.quality.viewer.flowingAtEnd && sent > 10000);
      return;
    }
    throw Error("Lab timeout");
  }
  if (mode === "cancel") {
    const kernel = {
      scenario: (await api("/lab/api/catalog")).presets[4],
      nat: true,
    };
    for (const task of [
      { kind: "kernel", kernel },
      {
        kind: "load",
        load: {
          rooms: 6,
          peers: 3,
          publishers: 2,
          subscriptions: 1,
          rate: 4,
          seconds: 40,
        },
      },
    ]) {
      const j = await api("/qa/task", task, true, 202);
      await sleep(5200);
      await api("/qa/task", task, true, 409);
      await api("/qa/cancel", { id: j.id });
      let t;
      for (let i = 0; i < 45; i++) {
        t = await api("/qa/job?id=" + j.id);
        if (t.end) break;
        await sleep(700);
      }
      console.log(
        "canceled",
        task.kind,
        t.stage,
        t.result?.released ?? t.load?.released,
      );
      assert.equal(t.stage, "canceled");
      assert.ok(t.result?.released || t.load?.released);
    }
    return;
  }
  if (mode === "matrix") {
    const presets = (await api("/lab/api/catalog")).presets;
    const batch = {
      fallback: [1, 0, true, true],
      route: [1, 120, false],
      burst: [0, 160, true],
      nat: [6, 0, true],
      tcp: [2, 0, true, true],
      offline: [4, 0, true],
      signal: [3, 0, true],
      shared: [5, 1300, true],
      calibrate: [1, 300, true],
      rebind: [1, 0, true],
    };
    let failures = 0;
    for (const name of process.argv.slice(3)) {
      const [i, probeKbps, nat, tcp] = batch[name];
      const scenario = structuredClone(presets[i]);
      if (name === "calibrate") {
        scenario.durationMs = 19000;
        scenario.timeline = [
          { atMs: 3000, link: "wifi", up: { delayMs: 80 } },
          {
            atMs: 8000,
            link: "wifi",
            up: {},
            down: {
              delayMs: 60,
              jitterMs: 10,
              reorderPct: 10,
              duplicatePct: 10,
              lossPct: 3,
            },
          },
          { atMs: 15000, link: "wifi", down: {} },
        ];
      }
      if (name === "rebind") {
        scenario.timeline = [{ atMs: 4000, peer: "viewer", rebind: true }];
        scenario.durationMs = 22000;
      }
      if (name === "shared") {
        scenario.timeline[0].down.kbps = 2000;
        scenario.durationMs = 24000;
      }
      console.log("test", name);
      try {
        const j = await runTask("kernel", {
          kernel: {
            scenario,
            nat,
            tcp,
            fallback: name === "fallback",
            probeKbps,
            approximate: true,
          },
        });
        const result = j.result;
        const last = result.windows.at(-1).clients;
        assert.ok(result.mappings.every((m) => m.packets > 0));
        assert.ok(
          result.applied?.length === scenario.timeline.length ||
            !scenario.timeline.length,
        );
        assert.ok(last[1].packets > 0);
        if (name === "fallback") {
          console.log("UDP attempts", result.udpAttempts);
          assert.ok(Object.values(result.udpAttempts).every((n) => n > 0));
        }
        if (name === "calibrate") {
          const samples = result.windows
            .filter((w) => w.atMs > 4100 && w.atMs < 7900)
            .map((w) => w.clients[1].probeRttMs);
          console.log(
            "one-way RTT",
            samples,
            "holes",
            last[1].probeHoles,
            "reorder",
            last[1].probeReordered,
            "duplicate",
            last[1].probeDuplicates,
          );
          assert.ok(
            samples.length > 0 && samples.every((r) => r >= 72 && r < 130),
          );
          assert.ok(last[1].probeDuplicates > 0 && last[1].probeReordered > 0);
        }
        if (name === "nat" || name === "rebind") {
          assert.equal(result.mappings.length, 3);
          assert.notEqual(result.mappings[1].ports, result.mappings[2].ports);
        }
        if (name === "tcp" || name === "offline") {
          assert.ok(result.links["wifi/down"].blocked > 0);
          assert.ok(last[1].maxGapMs >= 4000);
        }
        if (name === "shared") {
          const window = result.windows.filter(
            (w) => w.atMs >= 6100 && w.atMs <= 15100,
          );
          const rates = last.map((_, i) =>
            Math.round(
              (((window.at(-1).clients[i].probeBytes || 0) -
                (window[0].clients[i].probeBytes || 0)) *
                8) /
                (window.at(-1).atMs - window[0].atMs),
            ),
          );
          console.log("calibration kbps", rates);
          assert.ok(rates[1] + rates[2] < 2100 && rates[3] > 1180);
        }
        console.log("PASS", name);
      } catch (e) {
        console.log("FAIL", name, String(e.message).split("\n")[0]);
        failures++;
      }
    }
    if (failures) throw Error(failures + " kernel cases failed");
    return;
  }
  if (mode === "kernel") {
    const scenarios = (await api("/lab/api/catalog")).presets;
    return runTask("kernel", {
      kernel: {
        scenario: scenarios[Number(process.argv[3] || 1)],
        tcp: process.argv.includes("tcp") || undefined,
        probeKbps: Number(process.argv[4]) || undefined,
        nat: !process.argv.includes("route"),
        approximate: true,
      },
    });
  }
  assert.equal(mode, "health");
}
main().catch((e) => {
  console.error(e.name, String(e.message).split("\n")[0].slice(0, 140));
  process.exitCode = 1;
});
