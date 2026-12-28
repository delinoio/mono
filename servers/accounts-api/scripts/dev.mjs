// SPDX-License-Identifier: FSL-1.1-ALv2

// Development launcher for accounts-api (`pnpm --filter @servers/accounts-api dev`).
//
// It builds the server and runs the binary in place of
// `go run ./cmd/accounts-api`. The process lifecycle (signals, the POSIX
// supervisor and the removal of the build output) is described in
// `servers/internal/devlauncher/launcher.mjs`.
//
// The server needs Postgres and the billing configuration. When DATABASE_URL
// is unset, empty or only ASCII white space, the launcher prints an
// `accounts_api_dev_skipped` record and exits with status 0 instead of
// failing, so the root `pnpm dev` keeps running the other development servers
// on machines without a database or Infisical. A value that consists only of
// Unicode white space, such as U+00A0, is not unset: the launcher passes it on
// and the server rejects it. When CORS_ORIGINS is unset, empty or only ASCII
// white space, it allows the web app's development origins in addition to the
// production origin: http://127.0.0.1:13100 (the fixed port of `dev:app` and
// `PORTLESS=0`) and https://accounts.delino.localhost and
// http://accounts.delino.localhost (the portless URL with the default proxy and
// with an unprivileged proxy). When WEB_ORIGIN is unset, empty or only ASCII
// white space, invitation links point to https://accounts.delino.localhost. A
// proxy on a custom PORTLESS_PORT adds that port to the URL; set CORS_ORIGINS
// and WEB_ORIGIN to it there. On Windows, where environment variable names are
// case-insensitive, an existing `cors_origins` or `Web_Origin` counts as the
// setting: the launcher keeps a nonempty value and writes a default into that
// same entry, so the server never receives a second spelling. On POSIX only the
// exact uppercase names count and differently cased names stay distinct
// variables.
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

const DevelopmentWebOrigins = Object.freeze([
  "http://127.0.0.1:13100",
  "https://accounts.delino.localhost",
  "http://accounts.delino.localhost",
  "http://127.0.0.1:14100",
  "https://console.delino.localhost",
  "http://console.delino.localhost",
]);
const ProductionWebOrigin = "https://accounts.delino.io";
const DevelopmentInvitationOrigin = "https://accounts.delino.localhost";

// Builds the environment of the build and the server: a copy of `baseEnv`
// with the development defaults for the settings that are unset. Exported for
// the launcher tests, which run it with both platform rules.
export function resolveChildEnv(baseEnv, platform = process.platform) {
  const env = { ...baseEnv };
  applyEnvDefault(
    env,
    "CORS_ORIGINS",
    [
      ProductionWebOrigin,
      "https://console.delino.io",
      ...DevelopmentWebOrigins,
    ].join(","),
    platform,
  );
  applyEnvDefault(env, "WEB_ORIGIN", DevelopmentInvitationOrigin, platform);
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
    service: "accounts-api",
    eventPrefix: "accounts_api",
    resolveChildEnv,
  });
}
