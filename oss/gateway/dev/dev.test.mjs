// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import manifest from "./package.json" with { type: "json" };
import turbo from "./turbo.json" with { type: "json" };

function launch(env, ...args) {
  return spawnSync(process.execPath, ["dev.mjs", ...args], {
    cwd: import.meta.dirname,
    env,
    encoding: "utf8",
    timeout: 10000,
  });
}

test("the self-hosted Gateway uses its own Portless route", () => {
  assert.equal(manifest.portless.name, "gateway.oss");
  assert.equal(
    manifest.scripts[manifest.portless.script],
    "node dev.mjs --serve",
  );
});

test("Gateway development and tests require the console bundle", () => {
  for (const task of ["dev", "dev:gateway", "test"]) {
    assert.deepEqual(turbo.tasks[task].dependsOn, [
      "@apps/delino-gateway#build",
    ]);
  }
});

test("both Gateway development tasks receive the same installation settings", () => {
  assert.deepEqual(
    turbo.tasks.dev.passThroughEnv,
    turbo.tasks["dev:gateway"].passThroughEnv,
  );
});

test("standalone development requires settings before starting Portless", () => {
  const result = launch({ PATH: "", MASTER_KEY: "private" }, "--required");
  assert.equal(result.status, 1);
  assert.deepEqual(JSON.parse(result.stderr), {
    event: "gateway_dev_failed",
    missing: ["DATABASE_URL"],
  });
});

test("missing settings skip the build without logging values", () => {
  const database = "DATABASE_URL";
  const key = "MASTER_KEY";
  for (const [settings, missing] of [
    [{}, [database, key]],
    [{ [database]: "private", [key]: " " }, [key]],
    [{ [key]: "private", [database]: "" }, [database]],
  ]) {
    const result = launch({ PATH: "", ...settings });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stderr), {
      event: "gateway_dev_skipped",
      missing,
    });
    assert.equal(result.stdout, "");
  }
});

test(
  "configured development builds and serves the Gateway and returns its status",
  {
    skip: process.platform === "win32",
  },
  (t) => {
    const dir = mkdtempSync(join(tmpdir(), "gateway-dev-test-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    writeFileSync(
      join(dir, "go"),
      `#!/bin/sh
set -eu
test "$1 $2 $3 $5" = "build -tags=gateway_console -o ./oss/gateway/cmd/delino-gateway"
test -f "$5/main.go"
cat > "$4" <<'SH'
#!/bin/sh
set -eu
test "$1" = serve
test "$DATABASE_URL" = database
test "$MASTER_KEY" = key
echo "$ADDR"
exit 42
SH
chmod +x "$4"
`,
      { mode: 0o755 },
    );
    const env = {
      PATH: dir + ":/usr/bin:/bin",
      TMPDIR: dir,
      DATABASE_URL: "database",
      MASTER_KEY: "key",
      PORT: "4567",
      HOST: "0.0.0.0",
    };
    const custom = "127.0.0.1:9876";
    for (const [args, settings, address] of [
      [
        [],
        { PORTLESS: "0", PORTLESS_URL: "https://stale.localhost" },
        "127.0.0.1:13800",
      ],
      [["--required"], { PORTLESS: "skip", ADDR: custom }, custom],
      [[], { PORTLESS: "false" }, "127.0.0.1:13800"],
      [["--serve"], {}, "127.0.0.1:13800"],
      [
        ["--serve"],
        { PORTLESS_URL: "https://gateway.oss.localhost", ADDR: custom },
        "127.0.0.1:4567",
      ],
    ]) {
      const result = launch({ ...env, ...settings }, ...args);
      assert.equal(result.status, 42, result.stderr);
      assert.equal(result.stdout.trim(), address);
      assert.deepEqual(readdirSync(dir), ["go"]);
    }
  },
);
