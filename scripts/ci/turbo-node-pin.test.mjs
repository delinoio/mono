// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../..", import.meta.url));
// The package entry point runs under Node directly, unlike the `.bin` shell
// shim, which needs `sed` and `dirname` on PATH.
const turbo = join(root, "node_modules", "turbo", "bin", "turbo");

// Cacheable workspace tasks whose results depend on the Node.js runtime that
// `.nvmrc` pins.
const cacheableTasks = ["build", "lint", "typecheck", "test"];
// A package that defines a script for every cacheable task. Turbo still emits
// a hashed row with the placeholder command below for a task that the package
// does not define, so the fixture must prove that each row runs a real script.
const package_ = "ownsand-sdk";
// The package's workspace dependency, which the `build` task depends on.
const fixtureDirectories = ["packages/ownsand-sdk", "protos/delino/ownsand"];
const missingCommand = "<NONEXISTENT>";

// Copy only the files that define the workspace graph, the task configuration
// and the Node.js pin, so the dry run neither needs installed dependencies nor
// can touch the checkout.
function scratchCopy(t) {
  const cwd = mkdtempSync(join(tmpdir(), "turbo-node-pin-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const copy = (path) => {
    if (!existsSync(join(root, path))) {
      return;
    }
    mkdirSync(dirname(join(cwd, path)), { recursive: true });
    copyFileSync(join(root, path), join(cwd, path));
  };
  for (const path of [
    "package.json",
    "turbo.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    ".nvmrc",
  ]) {
    copy(path);
  }
  const manifest = readFileSync(join(root, "pnpm-workspace.yaml"), "utf8");
  // Workspace packages are found through the globs of the manifest; copy the
  // package files of the selected package and its workspace dependencies.
  for (const directory of fixtureDirectories) {
    copy(`${directory}/package.json`);
    copy(`${directory}/turbo.json`);
  }
  writeFileSync(join(cwd, "pnpm-workspace.yaml"), manifest);
  return cwd;
}

// Return the task hash of every cacheable task of the selected package.
function taskHashes(cwd) {
  const result = spawnSync(
    process.execPath,
    [turbo, "run", ...cacheableTasks, `--filter=${package_}`, "--dry=json"],
    {
      cwd,
      encoding: "utf8",
      env: {
        PATH: dirname(process.execPath),
        HOME: cwd,
        TURBO_TELEMETRY_DISABLED: "1",
        DO_NOT_TRACK: "1",
        TURBO_NO_UPDATE_NOTIFIER: "1",
      },
    },
  );
  assert.equal(
    result.status,
    0,
    `turbo dry run failed: ${result.stderr}${result.error ?? ""}`,
  );
  const dry = JSON.parse(result.stdout.slice(result.stdout.indexOf("{")));
  const hashes = {};
  for (const task of dry.tasks) {
    if (task.package === package_ && cacheableTasks.includes(task.task)) {
      // A hash alone does not prove that the task exists: Turbo hashes the
      // placeholder command of an undefined script as well.
      assert.ok(
        typeof task.command === "string" &&
          task.command.trim() !== "" &&
          task.command !== missingCommand,
        `the ${task.task} task of ${package_} must have an executable command, got ${JSON.stringify(task.command)}`,
      );
      assert.equal(
        task.resolvedTaskDefinition?.cache,
        true,
        `the ${task.task} task of ${package_} must have caching enabled`,
      );
      hashes[task.task] = task.hash;
    }
  }
  assert.deepEqual(
    Object.keys(hashes).sort(),
    [...cacheableTasks].sort(),
    `the dry run must list every cacheable task of ${package_}`,
  );
  return hashes;
}

test("the root configuration declares the Node.js pin as a global dependency", () => {
  const config = JSON.parse(readFileSync(join(root, "turbo.json"), "utf8"));
  assert.ok(
    config.globalDependencies?.includes(".nvmrc"),
    "root turbo.json globalDependencies must list .nvmrc",
  );
});

test("task hashes are stable while .nvmrc is unchanged", (t) => {
  const cwd = scratchCopy(t);
  assert.deepEqual(taskHashes(cwd), taskHashes(cwd));
});

test("changing only .nvmrc changes the hash of every cacheable task", (t) => {
  const cwd = scratchCopy(t);
  const before = taskHashes(cwd);
  const pin = readFileSync(join(cwd, ".nvmrc"), "utf8").trim();
  writeFileSync(join(cwd, ".nvmrc"), `${pin}.1\n`);
  const after = taskHashes(cwd);
  for (const task of cacheableTasks) {
    assert.notEqual(
      after[task],
      before[task],
      `the ${task} task hash must change with .nvmrc`,
    );
  }
});

test("the sandcrew-bridge test task keeps its explicit .nvmrc input", () => {
  const config = JSON.parse(
    readFileSync(join(root, "cmds", "sandcrew-bridge", "turbo.json"), "utf8"),
  );
  assert.ok(config.tasks.test.inputs.includes("$TURBO_ROOT$/.nvmrc"));
});
