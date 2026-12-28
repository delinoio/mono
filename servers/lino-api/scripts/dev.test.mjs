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
  assert.equal(JSON.parse(result.stderr).event, "lino_api_dev_skipped");
});

test("run the Lino command and propagate its exit status", async () => {
  const env = { DATABASE_URL: "database" };
  const status = await start(env, (target, args, buildFlags) => {
    assert.equal(target, "./servers/lino-api/cmd/lino-api");
    assert.deepEqual(args, ["-dev"]);
    assert.deepEqual(buildFlags, ["-buildvcs=false"]);
    return 42;
  });
  assert.equal(status, 42);
});
