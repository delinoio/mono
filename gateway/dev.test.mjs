// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import turbo from "./turbo.json" with { type: "json" };

function launch(env) {
  return spawnSync(process.execPath, ["dev.mjs"], {
    cwd: import.meta.dirname,
    env,
    encoding: "utf8",
    timeout: 10000,
  });
}

test("both Gateway development tasks receive the same installation settings", () => {
  assert.deepEqual(
    turbo.tasks.dev.passThroughEnv,
    turbo.tasks["dev:gateway"].passThroughEnv,
  );
});

test("missing settings skip the build without logging values", () => {
  const database = "DELINO_GATEWAY_DATABASE_URL";
  const key = "DELINO_GATEWAY_MASTER_KEY";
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
test "$1 $2 $4" = "build -o ./cmds/delino-gateway"
test -f "$4/main.go"
cat > "$3" <<'SH'
#!/bin/sh
set -eu
test "$1" = serve
test "$DELINO_GATEWAY_DATABASE_URL" = database
test "$DELINO_GATEWAY_MASTER_KEY" = key
test "$DELINO_GATEWAY_ADDR" = 127.0.0.1:9876
exit 42
SH
chmod +x "$3"
`,
      { mode: 0o755 },
    );
    const result = launch({
      PATH: dir + ":/usr/bin:/bin",
      TMPDIR: dir,
      DELINO_GATEWAY_DATABASE_URL: "database",
      DELINO_GATEWAY_MASTER_KEY: "key",
      DELINO_GATEWAY_ADDR: "127.0.0.1:9876",
    });
    assert.equal(result.status, 42, result.stderr);
    assert.deepEqual(readdirSync(dir), ["go"]);
  },
);
