// SPDX-License-Identifier: FSL-1.1-ALv2

// Development launcher for ownsand-api (`pnpm --filter @servers/ownsand-api dev`).
//
// It builds the server and runs the binary in place of
// `go run ./cmd/ownsand-api`. The process lifecycle (signals, the POSIX
// supervisor and the removal of the build output) is described in
// `servers/internal/devlauncher/launcher.mjs`.
//
// The server needs Postgres. An empty value (empty or only ASCII white space)
// counts as unset for DATABASE_URL, CORS_ORIGINS and ALLOW_DIRECT_CLIENT_ADDRESS,
// as it does for the server. When DATABASE_URL is unset, the
// launcher prints an `ownsand_api_dev_skipped` record and exits with status 0
// instead of failing, so the root `pnpm dev` keeps running the other
// development servers on machines without a database. When
// CORS_ORIGINS is unset, it allows the console's development origins in
// addition to the production origin: http://127.0.0.1:14100 (the fixed port
// of `dev:app` and `PORTLESS=0`) and https://console.delino.localhost and
// http://console.delino.localhost (the portless URL of the console with the
// default proxy and with an unprivileged proxy). A proxy on a custom
// PORTLESS_PORT adds that port to the URL; set CORS_ORIGINS to it there.
// When ALLOW_DIRECT_CLIENT_ADDRESS is unset, it sets it to true: the development
// server is reached directly, so the TCP peer is the client address for rate
// limits. TRUST_PROXY_CLIENT_ADDRESS=true still takes precedence. On Windows,
// where environment variable names are case-insensitive, an existing
// `cors_origins` or `Allow_Direct_Client_Address` counts as the setting: the
// launcher keeps a nonempty value and writes a default into that same entry, so
// the server never receives a second spelling. On POSIX only the exact
// uppercase names count and differently cased names stay distinct variables.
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
import { runDevLauncher } from "../../internal/devlauncher/launcher.mjs";

const DevelopmentConsoleOrigins = Object.freeze([
  "http://127.0.0.1:14100",
  "https://console.delino.localhost",
  "http://console.delino.localhost",
]);
const ProductionConsoleOrigin = "https://console.delino.io";

// Builds the environment of the build and the server: a copy of `baseEnv`
// with the development defaults for the settings that are unset. Exported for
// the launcher tests, which run it with both platform rules.
export function resolveChildEnv(baseEnv, platform = process.platform) {
  const env = { ...baseEnv };
  applyEnvDefault(env, "ALLOW_DIRECT_CLIENT_ADDRESS", "true", platform);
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
  await runDevLauncher({
    scriptPath,
    packageDir: resolve(dirname(scriptPath), ".."),
    service: "ownsand-api",
    eventPrefix: "ownsand_api",
    resolveChildEnv,
  });
}
