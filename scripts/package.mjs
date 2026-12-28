// Package previously built binaries and assets. This script never deploys.
import {
  existsSync,
  readFileSync,
  mkdirSync,
  mkdtempSync,
  copyFileSync,
  readdirSync,
  cpSync,
  rmSync,
} from "node:fs";
import { resolve, join } from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { copyAssets, pveFiles } from "./physical-assets.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));
process.chdir(root);
const observer = resolve(process.env.OBSERVER_SRC || "../lk-media-observer");
const options = new Set(process.argv.slice(2));
if (
  [...options].some(
    (x) => !["--observer", "--windows", "--candidate"].includes(x),
  )
)
  throw Error("supported options: --windows --observer --candidate");
const windows = options.has("--windows");
const ext = windows ? ".exe" : "";
const name =
  "lk-network-lab-" +
  (windows ? "windows" : "linux") +
  "-amd64" +
  (options.has("--observer") ? "-observer" : "") +
  ".tgz";
mkdirSync(".tmp", { recursive: true });
const stage = mkdtempSync(resolve(".tmp", "package-"));
try {
  for (const dir of ["bin", "dist", "docs", "deploy", "examples"])
    mkdirSync(join(stage, dir));
  copyFileSync("bin/lab" + ext, join(stage, "bin/lab" + ext));
  for (const file of [
    "dist/session.js",
    ...(options.has("--candidate") ? ["dist/session-npm.js"] : []),
  ]) {
    copyFileSync(file, join(stage, file));
    if (existsSync(file + ".LEGAL.txt"))
      copyFileSync(file + ".LEGAL.txt", join(stage, file + ".LEGAL.txt"));
  }
  for (const dir of ["docs", "examples"])
    cpSync(dir, join(stage, dir), { recursive: true });
  for (const file of ["README.md", "deploy/install-user.sh"])
    copyFileSync(file, join(stage, file));
  copyAssets(stage);
  copyAssets(stage, pveFiles);
  if (options.has("--observer")) {
    const target = join(stage, "observer");
    mkdirSync(join(target, "bin"), { recursive: true });
    cpSync(join(observer, "dist"), join(target, "dist"), { recursive: true });
    copyFileSync(
      join(observer, "bin/observer" + ext),
      join(target, "bin/observer" + ext),
    );
    const version = JSON.parse(
      readFileSync(join(observer, "sdk/package.json"), "utf8"),
    ).version;
    const pkg = "bin/lk-media-observer-client-" + version + ".tgz";
    copyFileSync(join(observer, pkg), join(target, pkg));
  }
  execFileSync(
    "tar",
    ["-czf", "bin/" + name, "-C", stage, ...readdirSync(stage)],
    { stdio: "inherit" },
  );
  console.log("bin/" + name);
} finally {
  // This path was allocated above, under the repository's local staging root.
  if (stage.startsWith(resolve(".tmp", "package-")))
    rmSync(stage, { recursive: true, force: true });
}
