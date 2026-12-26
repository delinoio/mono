// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

function launch(env) {
  return spawnSync(process.execPath, ["dev.mjs"], {
    cwd: import.meta.dirname,
    env,
    encoding: "utf8",
    timeout: 10000,
  });
}

test("Cloud skips the API when the Logto issuer is missing", () => {
  const result = launch({ PATH: "", DATABASE_URL: "db", MASTER_KEY: "key" });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stderr), {
    event: "gateway_api_dev_skipped",
    missing: ["LOGTO_ISSUER"],
  });
});

test(
  "Cloud starts the API in development mode",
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
    const result = launch(env);
    assert.equal(result.status, 42, result.stderr);
  },
);

test("Fly routes gateway to the packaged http1 server", () => {
  const { deploy } = JSON.parse(
    readFileSync(new URL("./package.json", import.meta.url), "utf8"),
  );
  assert.equal(deploy.target, "fly");
  assert.equal(deploy.hostname, "gateway.api.delino.io");
  assert.equal(deploy.upstreamProtocol ?? "http1", "http1");
  const image = readFileSync(new URL("./Dockerfile", import.meta.url), "utf8");
  assert.ok(image.includes(`ENTRYPOINT ["/usr/local/bin/${deploy.service}"]`));
});
