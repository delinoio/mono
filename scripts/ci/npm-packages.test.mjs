// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  checkTarball,
  parsePackages,
  publish,
  run,
  tarballName,
} from "./npm-packages.mjs";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const packages = [
  { name: "@delino/a", dir: "protos/delino/a", version: "1.2.3" },
  { name: "@delino/b", dir: "oss-servers/b", version: "1.2.3" },
];

test("NPM_PACKAGES must be a list of planned packages", () => {
  assert.deepEqual(parsePackages(JSON.stringify(packages)), packages);
  for (const value of [
    undefined,
    "",
    "{}",
    "[]",
    JSON.stringify([{ ...packages[0], name: "a" }]),
    JSON.stringify([{ ...packages[0], dir: "../a" }]),
    JSON.stringify([{ ...packages[0], version: "1.2.3-rc.0" }]),
  ]) {
    assert.throws(() => parsePackages(value), /NPM_PACKAGES is not/);
  }
});

test("a tarball must hold the planned package and its files", () => {
  const manifest = {
    name: "@delino/b",
    version: "1.2.3",
    dependencies: { "@delino/a": "1.2.3" },
    exports: { ".": { types: "./dist/i.d.ts", default: "./dist/i.js" } },
  };
  const files = [
    "LICENSE",
    "NOTICE",
    "README.md",
    "dist/i.d.ts",
    "dist/i.js",
  ].map((file) => `package/${file}`);
  checkTarball(manifest, files, packages[1]);
  for (const [changes, message] of [
    [{ version: "0.0.0" }, /holds @delino\/b@0\.0\.0/],
    [
      { dependencies: { "@delino/a": "workspace:*" } },
      /dependencies\.@delino\/a is workspace:\*/,
    ],
    [{ exports: "./src/i.ts" }, /has no \.\/src\/i\.ts/],
    [{ exports: undefined }, /exports no file/],
  ]) {
    assert.throws(
      () => checkTarball({ ...manifest, ...changes }, files, packages[1]),
      message,
    );
  }
  assert.throws(
    () => checkTarball(manifest, files.slice(1), packages[1]),
    /has no LICENSE/,
  );
});

function fixture(t, published) {
  const directory = mkdtempSync(join(tmpdir(), "npm-packages-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  for (const pkg of packages)
    writeFileSync(join(directory, tarballName(pkg)), pkg.name);
  const calls = [];
  return {
    calls,
    publish: () =>
      publish(packages, directory, {
        inspect: () => {},
        runner: (file, args) => calls.push([file, ...args]),
        fetcher: async (url) => {
          const body = published[url];
          if (typeof body === "number") return { status: body, ok: false };
          if (body === undefined) return { status: 404, ok: false };
          return {
            status: 200,
            ok: true,
            json: async () => ({ dist: { integrity: body } }),
          };
        },
      }),
    directory,
  };
}

const url = (name) => `https://registry.npmjs.org/@delino%2f${name}/1.2.3`;
const integrity = (text) =>
  `sha512-${createHash("sha512").update(text).digest("base64")}`;

test("a command can pass its output through", () => {
  assert.equal(run(process.execPath, ["-p", "1"]), "1");
  assert.equal(run(process.execPath, ["-e", ""], { stdio: "inherit" }), "");
});

test("publish uploads the packages in plan order", async (t) => {
  const f = fixture(t, {});
  await f.publish();
  assert.deepEqual(
    f.calls.map((call) => call.slice(0, 3)),
    [
      ["npm", "publish", join(f.directory, "delino-a-1.2.3.tgz")],
      ["npm", "publish", join(f.directory, "delino-b-1.2.3.tgz")],
    ],
  );
});

test("a repeated publish uploads only the missing packages", async (t) => {
  const f = fixture(t, { [url("a")]: integrity("@delino/a") });
  await f.publish();
  assert.equal(f.calls.length, 1);
  assert.match(f.calls[0][2], /delino-b/);
});

test("publish uploads nothing when a version has other content or is unknown", async (t) => {
  for (const [answer, message] of [
    [integrity("other"), /already has this version with other content/],
    [503, /the registry answered 503/],
  ]) {
    const f = fixture(t, { [url("b")]: answer });
    await assert.rejects(f.publish(), message);
    assert.deepEqual(f.calls, []);
  }
});

// npm accepts a publish only from the workflow file and environment that the
// trusted publisher of each package names.
test("the publish job matches the trusted publisher and runs no build", () => {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  );
  const job = workflowJob(workflow, "publish-npm-packages");
  assert.match(job, /^ {4}environment: releases$/m);
  assert.match(job, /^ {6}id-token: write$/m);
  assert.match(job, /^ {4}runs-on: ubuntu-latest$/m);
  assert.doesNotMatch(job, /pnpm|secrets\./);
  assert.doesNotMatch(
    workflowJob(workflow, "build-npm-packages"),
    /environment:|id-token|secrets\./,
  );
  assert.match(
    workflowJob(workflow, "release"),
    /^ {8}build-npm-packages,$/m,
    "a failed npm build must stop the release before the tags exist",
  );
});
