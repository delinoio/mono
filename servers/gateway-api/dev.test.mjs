// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import manifest from "./package.json" with { type: "json" };

function launch(env, ...args) {
  return spawnSync(process.execPath, ["dev.mjs", ...args], {
    cwd: import.meta.dirname,
    env,
    encoding: "utf8",
    timeout: 10000,
  });
}

test("Cloud skips route registration when the Logto issuer is missing", () => {
  const result = launch({ PATH: "", DATABASE_URL: "db", MASTER_KEY: "key" });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stderr), {
    event: "gateway_api_dev_skipped",
    missing: ["LOGTO_ISSUER"],
  });
});

test("Portless routes Gateway Cloud to the API development listener", (t) => {
  assert.equal(manifest.portless.name, "gateway.delino");
  assert.equal(
    manifest.scripts[manifest.portless.script],
    "node dev.mjs --serve",
  );

  const root = mkdtempSync(join(tmpdir(), "gateway-cloud-route-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const cwd = join(root, "servers/gateway-api");
  const cli = join(cwd, "node_modules/portless/dist");
  mkdirSync(cli, { recursive: true });
  mkdirSync(join(root, "oss/gateway/dev"), { recursive: true });
  mkdirSync(join(root, "scripts/ci"), { recursive: true });
  for (const file of [
    "oss/gateway/dev/dev.mjs",
    "scripts/ci/workspace-node.mjs",
    "servers/gateway-api/dev.mjs",
  ]) {
    copyFileSync(new URL(`../../${file}`, import.meta.url), join(root, file));
  }
  writeFileSync(
    join(cli, "cli.js"),
    "console.log(JSON.stringify(process.argv.slice(2)))",
  );
  const result = spawnSync(process.execPath, ["dev.mjs"], {
    cwd,
    env: {
      DATABASE_URL: "db",
      MASTER_KEY: "key",
      LOGTO_ISSUER: "https://example.org/oidc",
    },
    encoding: "utf8",
    timeout: 10000,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout), [
    "run",
    "--prefix=",
    "--app-port=18800",
  ]);
});

test(
  "Cloud starts the API in development mode with or without the proxy",
  {
    skip: process.platform === "win32",
  },
  (t) => {
    const dir = mkdtempSync(join(tmpdir(), "gateway-api-dev-test-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    writeFileSync(
      join(dir, "go"),
      `#!/bin/sh
set -eu
test "$1 $2 $4" = "build -o ./servers/gateway-api/cmd/gateway-api"
test -f "$4/main.go"
cat > "$3" <<'SH'
#!/bin/sh
set -eu
test "$1" = -dev
exit 42
SH
chmod +x "$3"
`,
      { mode: 0o755 },
    );
    const env = {
      PATH: dir + ":/usr/bin:/bin",
      TMPDIR: dir,
      DATABASE_URL: "database",
      MASTER_KEY: "key",
      LOGTO_ISSUER: "https://example.org/oidc",
    };
    for (const result of [
      launch({ ...env, PORTLESS: "0" }),
      launch(env, "--serve"),
    ]) {
      assert.equal(result.status, 42, result.stderr);
    }
  },
);
