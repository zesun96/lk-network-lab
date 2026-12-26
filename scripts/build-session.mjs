// Bundle the local LiveKit SDK and observer into a self-contained test page.
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { existsSync } from "node:fs";
const observer = resolve(process.env.OBSERVER_SRC || "../lk-media-observer");
const require = createRequire(resolve(observer, "package.json"));
const esbuild = require("esbuild");
const sdk = resolve(
  process.env.LIVEKIT_JS || "../client-sdk-js/dist/livekit-client.esm.mjs",
);
const entry = existsSync(sdk)
  ? sdk
  : resolve(
      observer,
      "node_modules/livekit-client/dist/livekit-client.esm.mjs",
    );
if (process.env.LIVEKIT_JS && !existsSync(sdk))
  throw Error("LIVEKIT_JS does not exist");
await esbuild.build({
  entryPoints: [
    process.env.QA_PORTAL === "1" ? "session/qa.js" : "session/session.js",
  ],
  bundle: true,
  format: "iife",
  target: "es2022",
  platform: "browser",
  minify: true,
  legalComments: process.env.QA_PORTAL === "1" ? "eof" : "external",
  outfile:
    process.argv[2] ||
    (process.env.QA_PORTAL === "1" ? "dist/qa.js" : "dist/session.js"),
  alias: { "livekit-client": entry, observer: resolve(observer, "sdk/dist") },
  nodePaths: [resolve(observer, "node_modules")],
  define: { "process.env.NODE_ENV": '"production"' },
});
