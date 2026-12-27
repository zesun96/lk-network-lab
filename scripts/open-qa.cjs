// Launch an isolated QA browser. Verify the server over Node TLS before
// trusting its exact public key for this short-lived Chrome profile.
const { chromium } = require("../../client-sdk-js/node_modules/playwright");
const rememberLanguage = require("./launch-language.cjs");
const fs = require("node:fs"),
  path = require("node:path"),
  https = require("node:https"),
  crypto = require("node:crypto");
const target = new URL(process.env.QA_URL || "https://192.168.3.147:9443");
const dir = path.resolve(__dirname, "../state/access");
const tester = process.argv.includes("--tester"),
  check = process.argv.includes("--check");
async function secureOrigin() {
  if (
    target.protocol !== "https:" ||
    target.username ||
    target.password ||
    target.search ||
    target.hash ||
    target.pathname !== "/"
  )
    throw Error("Invalid QA_URL");
  const ca = fs.readFileSync(process.env.QA_CA || path.join(dir, "qa-ca.crt"));
  return new Promise((resolve, reject) => {
    const r = https.get(
      target.origin + "/healthz",
      { ca, agent: false },
      (res) => {
        const cert = new crypto.X509Certificate(
          res.socket.getPeerCertificate().raw,
        );
        const pin = crypto
          .createHash("sha256")
          .update(cert.publicKey.export({ format: "der", type: "spki" }))
          .digest("base64");
        let response = "";
        res.on("data", (chunk) => (response += chunk));
        res.on("error", reject);
        res.on("end", () => {
          try {
            const health = JSON.parse(response);
            if (
              res.statusCode !== 200 ||
              !health.qa ||
              (!tester && !health.operator)
            )
              throw Error("Wrong workstation or server");
            resolve(pin);
          } catch (e) {
            reject(e);
          }
        });
      },
    );
    r.on("error", reject);
    r.setTimeout(9000, () => r.destroy(Error("Server timeout")));
  });
}
async function main() {
  const pin = await secureOrigin();
  const browser = await chromium.launch({
    channel: "chrome",
    headless: check,
    args: ["--no-proxy-server", "--ignore-certificate-errors-spki-list=" + pin],
  });
  try {
    const context = await browser.newContext({ viewport: null });
    const p = await context.newPage();
    if (!check) await rememberLanguage(p, target.origin);
    const url = target.origin + (tester ? "/" : "/admin");
    const r = await p.goto(url, { waitUntil: "domcontentloaded" });
    if (!r.ok() || p.url() !== url) throw Error("Unexpected QA page");
    if (!tester) {
      const raw = fs
        .readFileSync(
          process.env.QA_ACCESS || path.join(dir, "private/operator.env"),
          "utf8",
        )
        .trim();
      const secret = /^QA_OPERATOR_SECRET=([a-f0-9]{48})$/.exec(raw)?.[1];
      if (!secret) throw Error("Incorrect access file");
      const ok = await p.evaluate(
        async (code) =>
          (
            await fetch("/qa/login", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ code, admin: true }),
            })
          ).ok,
        secret,
      );
      if (!ok) throw Error("Login refused");
      await p.reload();
      await p.locator("#dashboard").waitFor();
    } else await p.locator("#signin").waitFor();
    console.log("QA browser ready", url);
    if (!check && browser.isConnected())
      await new Promise((resolve) => browser.once("disconnected", resolve));
  } finally {
    await browser.close();
  }
}
main().catch((e) => {
  console.error(
    "QA could not start. Check the URL, local CA, workstation access and Chrome.",
    e.code || e.name,
  );
  process.exitCode = 1;
});
