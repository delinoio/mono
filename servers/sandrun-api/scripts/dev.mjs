// SPDX-License-Identifier: FSL-1.1-ALv2

// Development launcher for sandrun-api (`pnpm --filter @servers/sandrun-api dev`).
//
// It builds the server and runs the binary. The process lifecycle (signals, the
// POSIX coordinator and supervisors, the wait for the end of each process group
// and the removal of the build output) is described in
// `servers/internal/devlauncher/supervised-launcher.mjs`.
//
// The server needs Postgres and SANDRUN_SECRET_KEYS. A value that is empty or
// consists only of ASCII white space counts as unset for DATABASE_URL,
// CORS_ORIGINS, ALLOW_DIRECT_CLIENT_ADDRESS and METRICS_ADDR, as it does for
// the server.
// When DATABASE_URL is unset, the launcher prints a `sandrun_api_dev_skipped`
// record and exits with status 0 instead of failing, so the root `pnpm dev`
// keeps running the other development servers on machines without a
// database. The server listens on its development default
// 127.0.0.1:18400. When METRICS_ADDR is unset, the launcher sets the
// development metrics port 127.0.0.1:19400. When CORS_ORIGINS is unset, it
// allows the console's development origins in addition to the production
// origin: http://127.0.0.1:14100 (the fixed console port) and
// https://console.delino.localhost and http://console.delino.localhost (the
// portless URLs for Console). When
// ALLOW_DIRECT_CLIENT_ADDRESS is unset, it sets it to true: the development
// server is reached directly, so the TCP peer is the client address for rate
// limits. TRUST_PROXY_CLIENT_ADDRESS=true still takes precedence.
//
// A relative TMPDIR, TMP or TEMP is resolved against the invoking directory:
// the build and the server receive the absolute path (see
// `applyAbsoluteTemporaryDirs`).
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";
import {
  applyAbsoluteTemporaryDirs,
  applyEnvDefault,
} from "../../internal/devlauncher/env.mjs";
import { runSupervisedLauncher } from "../../internal/devlauncher/supervised-launcher.mjs";

const DevelopmentConsoleOrigins = Object.freeze([
  "http://127.0.0.1:14100",
  "https://console.delino.localhost",
  "http://console.delino.localhost",
]);
const ProductionConsoleOrigin = "https://console.delino.io";
const DevelopmentMetricsAddr = "127.0.0.1:19400";

// Builds the environment of the build and the server: a copy of `baseEnv`
// with the development defaults for the settings that are unset. Exported for
// the launcher tests, which run it with both platform rules.
export function resolveChildEnv(baseEnv, platform = process.platform) {
  const env = { ...baseEnv };
  applyEnvDefault(env, "ALLOW_DIRECT_CLIENT_ADDRESS", "true", platform);
  applyEnvDefault(env, "METRICS_ADDR", DevelopmentMetricsAddr, platform);
  applyEnvDefault(
    env,
    "CORS_ORIGINS",
    [ProductionConsoleOrigin, ...DevelopmentConsoleOrigins].join(","),
    platform,
  );
  applyAbsoluteTemporaryDirs(env, platform);
  return env;
}

// Run only when started as the entry point, so the launcher tests can import
// the helpers above without starting a build.
if (isWorkspaceCli(import.meta)) {
  const scriptPath = fileURLToPath(import.meta.url);
  await runSupervisedLauncher({
    scriptPath,
    packageDir: resolve(dirname(scriptPath), ".."),
    service: "sandrun-api",
    eventPrefix: "sandrun_api",
    resolveChildEnv,
  });
}
