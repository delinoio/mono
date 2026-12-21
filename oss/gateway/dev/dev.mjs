// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { constants, tmpdir } from "node:os";
import { join } from "node:path";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";

async function run(command, args, cwd = new URL("../../../", import.meta.url)) {
  const child = spawn(command, args, {
    cwd,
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
  const mode = process.argv[2];
  const missing = ["DATABASE_URL", "MASTER_KEY"].filter(
    (name) => !process.env[name]?.trim(),
  );
  if (missing.length) {
    const optional = mode === undefined;
    const event = optional ? "gateway_dev_skipped" : "gateway_dev_failed";
    console.error(JSON.stringify({ event, missing }));
    return optional ? 0 : 1;
  }

  const bypass = bypassPortless();
  if (mode !== "--serve" && !bypass) {
    return runPortless(import.meta.dirname);
  }

  process.env.ADDR =
    !bypass && process.env.PORTLESS_URL && process.env.PORT
      ? `127.0.0.1:${process.env.PORT}`
      : process.env.ADDR || "127.0.0.1:13800";

  return buildAndServe(
    "./oss/gateway/cmd/delino-gateway",
    ["serve"],
    ["-tags=gateway_console"],
  );
}

export function bypassPortless() {
  // Portless 0.18.1 detaches even a bypassed app on POSIX. Keep the direct
  // server in Turbo's process group until Portless stops detaching it on bypass.
  return ["0", "false", "skip"].includes(process.env.PORTLESS);
}

export function runPortless(packageDir, args = []) {
  return run(
    process.execPath,
    ["node_modules/portless/dist/cli.js", "run", "--prefix=", ...args],
    packageDir,
  );
}

export async function buildAndServe(target, args, buildFlags = []) {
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
      ...buildFlags,
      "-o",
      binary,
      target,
    ]);
    if (status !== 0) return status;
    return await run(binary, args);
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
