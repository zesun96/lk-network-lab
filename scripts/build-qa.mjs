// Assemble a Linux QA release without credentials, databases or workstation files.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import path from "node:path";
import { fileURLToPath } from "node:url";
const root = fileURLToPath(new URL("../", import.meta.url));
const observer = path.resolve(
  process.env.OBSERVER_SRC || path.join(root, "../lk-media-observer"),
);
const sfu = path.resolve(
  process.env.LIVEKIT_SERVER || path.join(root, "../others/livekit-server"),
);
const host = { ...process.env, GOWORK: "off" };
delete host.GOOS;
delete host.GOARCH;
// Build the sibling observer and the temporary SFU overlay with the same
// compiler as this module, even when their go.mod files choose older defaults.
const toolchain = execFileSync("go", ["env", "GOVERSION"], {
  cwd: root,
  env: host,
  encoding: "utf8",
  windowsHide: true,
}).trim();
if (/^go[0-9]+\.[0-9]+\.\d+$/.test(toolchain)) host.GOTOOLCHAIN = toolchain;
const linux = { ...host, GOOS: "linux", GOARCH: "amd64", CGO_ENABLED: "0" };
const extension = process.platform === "win32" ? ".exe" : "";
function run(exe, args, env = host, cwd = root) {
  execFileSync(exe, args, { cwd, env, windowsHide: true, stdio: "inherit" });
}
for (const dir of ["bin", "dist"])
  mkdirSync(path.join(root, dir), { recursive: true });
run(process.execPath, ["scripts/build-session.mjs"], {
  ...host,
  OBSERVER_SRC: observer,
  QA_PORTAL: "1",
});
run("ffmpeg", [
  "-nostdin",
  "-hide_banner",
  "-loglevel",
  "error",
  "-f",
  "lavfi",
  "-i",
  "testsrc2=size=320x180:rate=10",
  "-t",
  "8",
  "-c:v",
  "libvpx",
  "-b:v",
  "120k",
  "-g",
  "10",
  "-deadline",
  "realtime",
  "-cpu-used",
  "6",
  "-threads",
  "1",
  "-pix_fmt",
  "yuv420p",
  "-f",
  "ivf",
  "-y",
  "dist/qa.ivf",
]);
const build = ["build", "-trimpath", "-ldflags=-s -w", "-o"];
const builder = path.join(root, "bin", "sfu-build" + extension);
run("go", [...build, builder, "./cmd/sfu-build"], host, observer);
run(builder, ["-src", sfu, "-out", "bin/qa-sfu", "-private-ice-tcp"], linux);
run("go", [...build, "bin/qa", "./cmd/qa"], linux);
run(
  "go",
  [...build, path.join(root, "bin/qa-collector"), "./cmd/observer"],
  linux,
  observer,
);
run("go", [...build, "bin/qa-probe" + extension, "./cmd/qa-probe"]);
run(process.execPath, ["scripts/build-kernel.mjs"], linux);
const files = [
  "bin/qa",
  "bin/qa-sfu",
  "bin/qa-collector",
  "bin/qa-kernel",
  "dist/qa.js",
  "dist/qa.ivf",
  "deploy/install-qa.sh",
  "deploy/install-kernel.sh",
  "deploy/lkq-kernel.socket",
  "deploy/lkq-kernel@.service",
];
const sha = (file) =>
  createHash("sha256")
    .update(readFileSync(path.join(root, file)))
    .digest("hex");
const output = "bin/lk-qa-linux-amd64.tgz";
writeFileSync(
  path.join(root, "bin/qa.sha256"),
  files.map((f) => sha(f) + "  " + f + "\n").join(""),
);
run("tar", ["-czf", output, ...files, "bin/qa.sha256"]);
console.log(sha(output) + "  " + output);
