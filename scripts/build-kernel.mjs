// Enable active ICE/TCP only in isolated Go endpoints. Keep the module cache,
// the checked-out SDK and the normal load worker unchanged.
import { execFileSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  readdirSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
const root = fileURLToPath(new URL("../", import.meta.url));
const scratch = path.resolve(tmpdir());
mkdirSync(scratch, { recursive: true });
mkdirSync(path.join(root, "bin"), { recursive: true });
const work = mkdtempSync(path.join(scratch, "kernel-build-"));
const env = {
  ...process.env,
  GOOS: "linux",
  GOARCH: process.env.GOARCH || "amd64",
  CGO_ENABLED: "0",
  GOWORK: "off",
};
function go(...args) {
  return execFileSync("go", args, {
    cwd: root,
    env,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "inherit"],
  }).trim();
}
try {
  const mod = "github.com/livekit/server-sdk-go/v2";
  const sdk = go("list", "-m", "-f", "{{.Dir}}", mod);
  if (!sdk) throw Error("Run go mod download first");
  const local = path.join(work, "sdk");
  function copy(from, to) {
    mkdirSync(to, { recursive: true });
    for (const item of readdirSync(from, { withFileTypes: true })) {
      const dest = path.join(to, item.name),
        src = path.join(from, item.name);
      if (
        item.isDirectory() &&
        !item.name.startsWith(".") &&
        !["examples", "node_modules"].includes(item.name)
      )
        copy(src, dest);
      if (
        item.isFile() &&
        (item.name.endsWith(".go") ||
          ["go.mod", "go.sum", "LICENSE"].includes(item.name))
      ) {
        copyFileSync(src, dest);
        chmodSync(dest, 0o600);
      }
    }
  }
  copy(sdk, local);
  const target = path.join(local, "transport.go");
  const source = readFileSync(target, "utf8");
  const needle = "se := webrtc.SettingEngine{}";
  if (source.split(needle).length !== 2)
    throw Error("Unsupported Go SDK transport");
  chmodSync(target, 0o600);
  writeFileSync(
    target,
    source.replace(
      needle,
      needle +
        "\n\tse.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeTCP4})",
    ),
  );
  for (const file of ["go.mod", "go.sum"])
    copyFileSync(path.join(root, file), path.join(work, file));
  const modfile = "-modfile=" + path.join(work, "go.mod");
  go(
    "mod",
    "edit",
    modfile,
    "-replace=" + mod + "=" + local.split(path.sep).join("/"),
  );
  go(
    "build",
    modfile,
    "-trimpath",
    "-ldflags=-s -w -X main.activeTCP=enabled",
    "-o",
    "bin/qa-kernel",
    "./cmd/qa-kernel",
  );
} finally {
  if (
    path.dirname(work) === scratch &&
    path.basename(work).startsWith("kernel-build-")
  ) {
    try {
      rmSync(work, {
        recursive: true,
        force: true,
        maxRetries: 4,
        retryDelay: 100,
      });
    } catch (error) {
      if (error.code !== "EBUSY") throw error;
      console.warn(
        "Build succeeded. The OS still holds the temporary SDK directory",
        work,
      );
    }
  }
}
