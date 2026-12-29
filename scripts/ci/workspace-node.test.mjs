// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";

const root = new URL("../../", import.meta.url);
const rootDev = "scripts/dev/start-dev.mjs";
const entryPoints = [
  "scripts/ci/change-coverage.mjs",
  "scripts/ci/comparison.mjs",
  "scripts/ci/dependency-licenses.mjs",
  "scripts/ci/deploy-plan.mjs",
  "scripts/ci/format-changed.mjs",
  "scripts/ci/plan.mjs",
  "scripts/ci/repository-rules.mjs",
  "scripts/dev/rspress-preview.mjs",
  "scripts/dev/check-changed.mjs",
  "scripts/dev/qa/run.mjs",
  rootDev,
  "scripts/dev/start-portless-proxy.mjs",
  "scripts/dev/with-infisical.mjs",
  "cmds/sandcrew-bridge/scripts/build.mjs",
  "servers/accounts-api/scripts/dev.mjs",
  "servers/lino-api/scripts/dev.mjs",
  "servers/sandflow-api/scripts/dev.mjs",
  "servers/sandflow-api/scripts/worker.mjs",
  "servers/ownsand-api/scripts/dev.mjs",
  "servers/sandrun-api/scripts/dev.mjs",
];

function runCli(args) {
  const result = spawnSync(process.execPath, args, {
    cwd: root,
    env: {
      ...process.env,
      DATABASE_URL: "",
      GITHUB_OUTPUT: "",
      GITHUB_STEP_SUMMARY: "",
      PORTLESS: "0",
    },
    encoding: "utf8",
    timeout: 10_000,
  });
  assert.ifError(result.error);
  return result;
}

function runWithVersion(version, args) {
  // Simulate the detected version with the installed Node.js binary so the
  // tooling suite does not need to install extra runtimes.
  const preload = `Object.defineProperty(process.versions, "node", { value: ${JSON.stringify(version)} });`;
  return runCli([
    "--import",
    `data:text/javascript,${encodeURIComponent(preload)}`,
    ...args,
  ]);
}

test("workspace CLI entry points reject unsupported Node.js before work", () => {
  for (const entry of entryPoints) {
    const version = "24.7.0";
    const args = entry === rootDev ? [entry, "--dry=json"] : [entry];
    const result = runWithVersion(version, args);
    assert.equal(result.status, 1, entry);
    assert.equal(result.stdout, "", entry);
    assert.match(result.stderr, /^Node\.js 24\.7\.0 is unsupported\./, entry);
    assert.match(result.stderr, /requires Node\.js 24\.8\.0 or newer/, entry);
    assert.match(result.stderr, /\.nvmrc.*nvm install.*nvm use/, entry);
    assert.doesNotMatch(result.stderr.trim(), /\n/, entry);
  }
});

test("the CLI guard detects a direct invocation without import.meta.main", () => {
  const script = "cmds/sandcrew-bridge/scripts/build.mjs";
  const helper = new URL("scripts/ci/workspace-node.mjs", root).href;
  const url = new URL(script, root).href;
  const source = `import { isWorkspaceCli } from ${JSON.stringify(helper)};
isWorkspaceCli({ url: ${JSON.stringify(url)} });`;
  const result = runWithVersion("24.0.0", [
    "--input-type=module",
    "--eval",
    source,
    script,
  ]);
  assert.equal(result.status, 1);
  assert.equal(result.stdout, "");
  assert.match(result.stderr, /^Node\.js 24\.0\.0 is unsupported\./);
});

test("the formatter enters its CLI at the workspace minimum and pinned versions", () => {
  const manifest = JSON.parse(
    readFileSync(new URL("package.json", root), "utf8"),
  );
  const pin = readFileSync(new URL(".nvmrc", root), "utf8").trim();
  assert.equal(manifest.engines.node, ">=24.8.0");
  assert.match(pin, /^24\.\d+\.\d+$/);

  for (const version of ["24.8.0", pin]) {
    const result = runWithVersion(version, [
      "scripts/ci/format-changed.mjs",
      "--not-a-valid-option",
    ]);
    assert.equal(result.status, 2, version);
    assert.match(
      result.stderr,
      /ci_format_error.*--not-a-valid-option/,
      version,
    );
  }
});

test("root dev reaches Turbo at the workspace minimum", () => {
  const result = runWithVersion("24.8.0", [rootDev, "--dry=json"]);
  assert.equal(result.status, 0, result.stderr);
  // A dry run skips the proxy preflight, so no preflight record is logged.
  assert.doesNotMatch(result.stderr, /portless_proxy/);
  const graph = JSON.parse(result.stdout);
  assert.ok(graph.tasks.some((task) => task.task === "dev"));
});

test("importing the workspace CLIs does not start their commands", () => {
  const source = entryPoints
    .map((entry) => `import ${JSON.stringify(new URL(entry, root).href)};`)
    .join("\n");
  const result = runCli(["--input-type=module", "--eval", source]);
  assert.equal(result.status, 0);
  assert.equal(result.stdout, "");
  assert.equal(result.stderr, "");
});

test("old runtimes without node:buffer isUtf8 still print the diagnostic", () => {
  // Simulate Node.js 18.13 and 19.3, which lack the `isUtf8` export. The hook
  // replaces node:buffer with a module that omits it, so a static named import
  // of `isUtf8` fails at link time before the version guard can run.
  const hooks = `export async function load(url, context, next) {
  if (url === "node:buffer") {
    return {
      format: "module",
      shortCircuit: true,
      source:
        "import { createRequire } from 'node:module';" +
        "const { Buffer } = createRequire(process.cwd() + '/')('buffer');" +
        "export { Buffer };",
    };
  }
  return next(url, context);
}`;
  const hooksUrl = `data:text/javascript,${encodeURIComponent(hooks)}`;
  const preload = `import { register } from "node:module";
register(${JSON.stringify(hooksUrl)});
Object.defineProperty(process.versions, "node", { value: "18.13.0" });`;
  const preloadUrl = `data:text/javascript,${encodeURIComponent(preload)}`;
  for (const entry of [
    "scripts/ci/comparison.mjs",
    "scripts/ci/format-changed.mjs",
    "scripts/ci/plan.mjs",
  ]) {
    const result = runCli(["--import", preloadUrl, entry]);
    assert.equal(result.status, 1, entry);
    assert.equal(result.stdout, "", entry);
    assert.match(result.stderr, /^Node\.js 18\.13\.0 is unsupported\./, entry);
    assert.match(result.stderr, /requires Node\.js 24\.8\.0 or newer/, entry);
  }
});

test("old runtimes without node:util parseArgs still print the diagnostic", () => {
  // Simulate Node.js 18.0 to 18.2, which lack the `parseArgs` export. The hook
  // replaces node:util with a module that re-exports every other built-in
  // export, so a static named import of `parseArgs` fails at link time before
  // the version guard can run.
  const hooks = `import { createRequire } from "node:module";
export async function load(url, context, next) {
  if (url === "node:util") {
    const names = Object.keys(createRequire(process.cwd() + "/")("node:util"))
      .filter((name) => name !== "parseArgs" && /^[A-Za-z_$][\\w$]*$/.test(name));
    return {
      format: "module",
      shortCircuit: true,
      source:
        "import { createRequire } from 'node:module';" +
        "const util = createRequire(process.cwd() + '/')('util');" +
        names.map((name) => "export const " + name + " = util." + name + ";").join(""),
    };
  }
  return next(url, context);
}`;
  const hooksUrl = `data:text/javascript,${encodeURIComponent(hooks)}`;
  const preload = `import { register } from "node:module";
register(${JSON.stringify(hooksUrl)});
Object.defineProperty(process.versions, "node", { value: "18.0.0" });`;
  const preloadUrl = `data:text/javascript,${encodeURIComponent(preload)}`;
  for (const entry of [
    "scripts/ci/change-coverage.mjs",
    "scripts/ci/dependency-licenses.mjs",
    "scripts/ci/format-changed.mjs",
    "scripts/ci/comparison.mjs",
    "scripts/ci/plan.mjs",
    "scripts/ci/imported-skills.mjs",
    "scripts/ci/repository-rules.mjs",
    "scripts/dev/check-changed.mjs",
    "scripts/dev/qa/run.mjs",
    "scripts/dev/with-infisical.mjs",
  ]) {
    const result = runCli(["--import", preloadUrl, entry, "--help"]);
    assert.equal(result.status, 1, entry);
    assert.equal(result.stdout, "", entry);
    assert.match(result.stderr, /^Node\.js 18\.0\.0 is unsupported\./, entry);
    assert.match(result.stderr, /requires Node\.js 24\.8\.0 or newer/, entry);
    assert.match(result.stderr, /\.nvmrc/, entry);
    assert.match(result.stderr, /nvm install/, entry);
    assert.match(result.stderr, /nvm use/, entry);
    assert.doesNotMatch(result.stderr, /SyntaxError|\n\s+at /, entry);
  }
});
