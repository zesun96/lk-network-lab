// Assemble only the binaries and test harness used by the offline SFU sandbox.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const revision = "a04a278eb0376046604e1596b31c0db4e1ee4496";
const digest = "02d01fa91db78a94250379b982514bd2be413ee51f73df9c141386804662271c";
const archive = path.resolve(
  process.argv[2] || path.join(root, ".tmp", "livekit-global-scaling-" + revision + ".tar.gz"),
);
const sha = (file) => createHash("sha256").update(readFileSync(file)).digest("hex");
if (!existsSync(archive) || sha(archive) !== digest) {
  throw new Error("Missing or unexpected fanout source archive. See docs/cascade.zh-CN.md.");
}
const base = ["bin/qa-sfu", "bin/qa-collector", "dist/qa.ivf"];
for (const f of base) {
  if (!existsSync(path.join(root, f))) throw new Error("First run node scripts/build-qa.mjs");
}
mkdirSync(path.join(root, ".tmp"), { recursive: true });
const scratch = mkdtempSync(path.join(root, ".tmp", "cascade-"));
const fanout = path.join(scratch, "livekit-global-scaling-" + revision);
const output = path.join(root, "bin", "cascade");
mkdirSync(output, { recursive: true });
const host = { ...process.env, GOWORK: "off" };
const options = { windowsHide: true, cwd: root, env: host };
const version = execFileSync("go", ["env", "GOVERSION"], { ...options, encoding: "utf8" }).trim();
const linux = { ...host, GOTOOLCHAIN: version, GOOS: "linux", GOARCH: "amd64", CGO_ENABLED: "0" };
function run(tool, args, cwd = root, env = host) {
  execFileSync(tool, args, { ...options, cwd, env, stdio: "inherit" });
}

run("tar", ["-xzf", archive, "-C", scratch]);
const files = [];
for (const [name, args, pkg, cwd] of [
  ["fanoutd", ["build"], "./cmd/fanoutd", fanout],
  ["fanout-check", ["test", "-c", "-tags=integration"], "./integration", fanout],
  ["cascade-check", ["build"], "./cmd/cascade-check", root],
]) {
  run("go", [...args, "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
    "-o", path.join(output, name), pkg], cwd, linux);
  files.push(name);
}
run("go", ["mod", "verify"], fanout, linux);
for (const src of [...base, ...["run.sh", "stack.py", "measure.py", "faults.py", "decoder.py"]
  .map((name) => "tests/cascade/" + name)]) {
  const name = path.basename(src);
  copyFileSync(path.join(root, src), path.join(output, name));
  files.push(name);
}
copyFileSync(path.join(fanout, "LICENSE"), path.join(output, "LICENSE.fanout"));
writeFileSync(path.join(output, "build.json"), JSON.stringify({
  go: version, fanout: revision, sourceSha256: digest,
}, null, 2) + "\n");
files.push("LICENSE.fanout", "build.json");
writeFileSync(path.join(output, "SHA256SUMS"),
  files.map((f) => sha(path.join(output, f)) + "  " + f + "\n").join(""));
const bundle = path.join(root, "bin", "lk-cascade-linux-amd64.tgz");
run("tar", ["-czf", bundle, "-C", output, ...files, "SHA256SUMS"]);
console.log(sha(bundle) + "  " + bundle);
