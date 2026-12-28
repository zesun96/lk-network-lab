// Build an offline kit for the Debian amd64 guest and its controller.
// Never bundle an enrollment, user state, install media or SFU credentials.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { copyAssets, pveDocs, pveFiles } from "./physical-assets.mjs";

process.chdir(fileURLToPath(new URL("..", import.meta.url)));
const files = [
  "deploy/physical/lk-lab-gateway.service",
  ...pveFiles,
  ...pveDocs,
];
const bins = ["lab", "lab-gateway", "lab-peer"];
const hash = (file) =>
  createHash("sha256").update(readFileSync(file)).digest("hex");
const name = "lk-pve-linux-amd64.tgz";
const out = resolve("bin", name);
mkdirSync("bin", { recursive: true });
mkdirSync(".tmp", { recursive: true });
const root = realpathSync(".tmp");
const dir = mkdtempSync(join(root, "pve-kit-"));
try {
  copyAssets(dir, files);
  for (const bin of bins) {
    execFileSync(
      "go",
      [
        "build",
        "-trimpath",
        "-buildvcs=false",
        "-ldflags=-s -w",
        "-o",
        join(dir, bin),
        "./cmd/" + bin,
      ],
      {
        env: {
          ...process.env,
          CGO_ENABLED: "0",
          GOOS: "linux",
          GOARCH: "amd64",
        },
        stdio: "inherit",
      },
    );
  }
  const content = [...bins, ...files];
  writeFileSync(
    join(dir, "SHA256SUMS"),
    content.map((f) => hash(join(dir, f)) + "  " + f + "\n").join(""),
  );
  execFileSync("tar", ["-czf", out, "-C", dir, "SHA256SUMS", ...content], {
    stdio: "inherit",
  });
  writeFileSync(out + ".sha256", hash(out) + "  " + name + "\n");
  console.log(out, hash(out));
} finally {
  const stage = realpathSync(dir);
  if (
    stage === dir &&
    dirname(stage) === root &&
    /^pve-kit-[a-zA-Z0-9]+$/.test(basename(stage))
  ) {
    rmSync(stage, { recursive: true, force: true });
  }
}
