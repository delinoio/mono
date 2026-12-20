// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { constants, tmpdir } from "node:os";
import { join } from "node:path";
import { isWorkspaceCli } from "../scripts/ci/workspace-node.mjs";

async function run(command, args) {
  const child = spawn(command, args, {
    cwd: new URL("../", import.meta.url),
    stdio: "inherit",
    shell: false,
  });
  let received;
  const stop = (signal) => {
    if (received) return;
    received = signal;
    // Windows delivers Ctrl-C to the console process directly.
    if (process.platform !== "win32" || signal !== "SIGINT") child.kill(signal);
  };
  const signals = ["SIGINT", "SIGTERM", "SIGQUIT", "SIGHUP"];
  for (const signal of signals) process.on(signal, stop);
  try {
    return await new Promise((resolve, reject) => {
      child.once("error", reject);
      child.once("close", (code, signal) => {
        const stopped = received ?? signal;
        resolve(stopped ? 128 + constants.signals[stopped] : code);
      });
    });
  } finally {
    for (const signal of signals) process.off(signal, stop);
  }
}

async function main() {
  const missing = [
    "DELINO_GATEWAY_DATABASE_URL",
    "DELINO_GATEWAY_MASTER_KEY",
  ].filter((name) => !process.env[name]?.trim());
  if (missing.length) {
    console.error(JSON.stringify({ event: "gateway_dev_skipped", missing }));
    return 0;
  }

  // Run the binary directly so a SIGTERM to the launcher reaches the server.
  // With go run, SIGTERM can stop the Go tool and leave its server listening.
  const dir = mkdtempSync(join(tmpdir(), "delino-gateway-"));
  try {
    const binary = join(
      dir,
      process.platform === "win32" ? "gateway.exe" : "gateway",
    );
    const status = await run("go", [
      "build",
      "-o",
      binary,
      "./cmds/delino-gateway",
    ]);
    if (status !== 0) return status;
    return await run(binary, ["serve"]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "gateway_dev_failed", code: error.code }),
    );
    process.exitCode = 1;
  }
}
