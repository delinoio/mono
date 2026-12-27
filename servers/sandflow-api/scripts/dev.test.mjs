// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import test from "node:test";
import { start } from "./dev.mjs";

test("skip the server without a database before building", () => {
  const result = spawnSync(process.execPath, ["dev.mjs"], {
    cwd: import.meta.dirname,
    env: { PATH: "", DATABASE_URL: "   " },
    encoding: "utf8",
    timeout: 10000,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stderr).event, "sandflow_api_dev_skipped");
});

test("run the SandFlow command and propagate its exit status", async () => {
  const env = { DATABASE_URL: "database" };
  const status = await start(
    env,
    (target, args) => {
      assert.equal(target, "./servers/sandflow-api/cmd/sandflow-api");
      assert.deepEqual(args, ["-worker", "fixture-worker"]);
      return 42;
    },
    () => "fixture-worker",
  );
  assert.equal(status, 42);
  assert.deepEqual(env.CORS_ORIGINS.split(","), [
    "https://sandflow.delino.io",
    "http://127.0.0.1:14000",
    "https://sandflow.delino.localhost",
    "http://sandflow.delino.localhost",
    "https://console.delino.io",
    "http://127.0.0.1:14100",
    "https://console.delino.localhost",
    "http://console.delino.localhost",
  ]);
});

test("respect explicit browser origins", async () => {
  const env = { DATABASE_URL: "database", CORS_ORIGINS: "https://example.org" };
  await start(
    env,
    () => 0,
    () => "fixture-worker",
  );
  assert.equal(env.CORS_ORIGINS, "https://example.org");
});
