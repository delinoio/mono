// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, resolve } from "node:path";
import { requiredEnv } from "./session.ts";

export function consoleApp(configUrl: string, config?: string) {
  const manifestPath = createRequire(configUrl).resolve(
    "@rsbuild/core/package.json",
  );
  const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
  const rsbuildBin = resolve(dirname(manifestPath), manifest.bin.rsbuild);
  return {
    url: requiredEnv("E2E_CONSOLE_URL"),
    command: {
      executable: process.execPath,
      args: [
        rsbuildBin,
        "dev",
        ...(config ? ["--config", config] : []),
        "--env-dir",
        "e2e-api",
        "--host",
        "127.0.0.1",
        "--port",
        "{port}",
      ],
      env: {
        PUBLIC_API_ORIGIN: requiredEnv("E2E_API_URL"),
        PUBLIC_LOGTO_ENDPOINT: requiredEnv("E2E_LOGTO_ENDPOINT"),
        PUBLIC_LOGTO_APP_ID: requiredEnv("E2E_LOGTO_APP_ID"),
      },
      log: ".e2e/api/logs/app.log",
    },
  };
}
