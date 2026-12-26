// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";

test("the dev task skips the server without a database", () => {
  for (const env of [{}, { DATABASE_URL: " " }]) {
    // Without PATH, a start of the Go toolchain would fail.
    const result = spawnSync(process.execPath, ["dev.mjs"], {
      cwd: import.meta.dirname,
      env: { PATH: "", ...env },
      encoding: "utf8",
      timeout: 10000,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stderr), {
      event: "delidev_api_dev_skipped",
      missing: ["DATABASE_URL"],
    });
  }
});

test("Fly routes delidev to the packaged http1 server", () => {
  const { deploy } = JSON.parse(
    readFileSync(new URL("./package.json", import.meta.url), "utf8"),
  );
  assert.equal(deploy.target, "fly");
  assert.equal(deploy.hostname, "delidev.api.delino.io");
  assert.equal(deploy.upstreamProtocol ?? "http1", "http1");
  const image = readFileSync(new URL("./Dockerfile", import.meta.url), "utf8");
  assert.ok(image.includes(`ENTRYPOINT ["/usr/local/bin/${deploy.service}"]`));
});
