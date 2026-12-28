// Build portable Linux gateway packages. No enrollment is generated.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { copyAssets, gatewayFiles, pveDocs } from "./physical-assets.mjs";

process.chdir(fileURLToPath(new URL("..", import.meta.url)));
const architectures = process.argv.slice(2);
if (!architectures.length) architectures.push("amd64", "arm64");
if (architectures.some((a) => a !== "amd64" && a !== "arm64"))
  throw Error("Usage: node scripts/package-gateway.mjs [amd64] [arm64]");

const files = [
  ...gatewayFiles,
  ...pveDocs,
  "docs/physical.md",
  "docs/devices.zh-CN.md",
  "docs/images/devices.png",
  "docs/physical.zh-CN.md",
  "docs/physical-metrics.zh-CN.md",
  "docs/physical-wiring.zh-CN.md",
  "docs/physical-network.zh-CN.md",
  "docs/physical-wiring.html",
];
const hash = (file) => createHash("sha256").update(readFileSync(file)).digest("hex");
mkdirSync("bin", { recursive: true });
mkdirSync(".tmp", { recursive: true });
for (const arch of new Set(architectures)) {
  const stage = mkdtempSync(resolve(".tmp", "gateway-"));
  try {
    const archive = "lab-gateway-linux-" + arch + ".tgz";
    const bin = "bin/lab-gateway";
    copyAssets(stage, files);
    mkdirSync(join(stage, "bin"));
    execFileSync(
      "go",
      ["build", "-trimpath", "-ldflags=-s -w", "-o", join(stage, bin), "./cmd/lab-gateway"],
      {
        env: { ...process.env, CGO_ENABLED: "0", GOOS: "linux", GOARCH: arch },
        stdio: "inherit",
      },
    );
    const contents = [bin, ...files];
    writeFileSync(
      join(stage, "SHA256SUMS"),
      contents.map((f) => hash(join(stage, f)) + "  " + f + "\n").join(""),
    );
    const out = join("bin", archive);
    execFileSync("tar", ["-czf", out, "-C", stage, "SHA256SUMS", ...contents], {
      stdio: "inherit",
    });
    writeFileSync(out + ".sha256", hash(out) + "  " + archive + "\n");
    console.log(out, hash(out));
  } finally {
    if (stage.startsWith(resolve(".tmp", "gateway-")))
      rmSync(stage, { recursive: true, force: true });
  }
}
