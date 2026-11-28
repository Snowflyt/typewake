#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import console from "node:console";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import process from "node:process";

const target = process.platform + "-" + process.arch;
const require = createRequire(import.meta.url);
let manifest;
try {
  manifest = require.resolve("@typewake/" + target + "/package.json");
} catch {
  console.error(
    "typewake: missing the binary for " + target + "; check that optional dependencies are enabled",
  );
  process.exit(1);
}

const executable = join(
  dirname(manifest),
  process.platform === "win32" ? "typewake.exe" : "typewake",
);
const result = spawnSync(executable, process.argv.slice(2), { stdio: "inherit" });
if (result.error) console.error("typewake: " + result.error.message);
process.exitCode = result.status ?? (result.signal === "SIGINT" ? 130 : 1);
