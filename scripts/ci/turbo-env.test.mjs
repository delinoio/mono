// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  globSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  parseWorkspaceEntries,
  WORKSPACE_MANIFEST_NAME,
} from "./workspace-manifest-fixture.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
// The package entry point runs under Node directly, unlike the `.bin` shell
// shim, which needs `sed` and `dirname` on PATH.
const turbo = join(root, "node_modules", "turbo", "bin", "turbo");

// The values are deliberately invalid or non-default so a dry run can only show
// them reaching a task through its declared pass-through variables.
const shellEnv = {
  ADDR: "127.0.0.1:9123",
  LOG_LEVEL: "debug",
  PUBLIC_API_ORIGIN: "ftp://bad",
  TAURI_DEV_HOST: "192.0.2.10",
};

// Expected `passThroughEnv` of each workspace `dev` task. `null` means that the
// task declares none, so Turbo's strict mode removes every shell variable.
const expectedPassThroughEnv = {
  // Turbo reports the pass-through list sorted.
  "accounts-api#dev": [
    "ADDR",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "DIRECT_DATABASE_URL",
    "EMAIL_FROM",
    "LOGTO_AUDIENCE",
    "LOGTO_ISSUER",
    "LOGTO_M2M_CLIENT_ID",
    "LOGTO_M2M_CLIENT_SECRET",
    "LOGTO_MANAGEMENT_ENDPOINT",
    "LOGTO_MANAGEMENT_RESOURCE",
    "LOG_LEVEL",
    "METRICS_ADDR",
    "OTEL_*",
    "PADDLE_API_KEY",
    "PADDLE_ENVIRONMENT",
    "PADDLE_SUBSCRIPTION_PRICE_ID",
    "PADDLE_TOP_UP_PRODUCT_ID",
    "PADDLE_WEBHOOK_SECRET",
    "RESEND_API_KEY",
    "RUN_MIGRATIONS",
    "USAGE_SERVICE_CLIENTS",
    "WEB_ORIGIN",
  ],
  "delino-accounts#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_PADDLE_CLIENT_TOKEN",
    "PUBLIC_PADDLE_ENVIRONMENT",
  ],
  "delidev#dev": ["TAURI_DEV_HOST"],
  // The frontend `dev` scripts run portless, which reads only its own
  // `PORTLESS` and `PORTLESS_*` settings from the shell. portless sets `PORT`
  // for the dev server itself, so `PORT` from the shell must not pass through.
  "delino-docs#dev": ["PORTLESS", "PORTLESS_*"],
  // Turbo reports the pass-through list sorted.
  "ownsand-api#dev": [
    "ACCOUNTS_API_ORIGIN",
    "ACCOUNTS_M2M_CLIENT_ID",
    "ACCOUNTS_M2M_CLIENT_SECRET",
    "ADDR",
    "ALLOW_DIRECT_CLIENT_ADDRESS",
    "BILLING_WRITE_OWNER_UNLINKS",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "DIRECT_DATABASE_URL",
    "LOGTO_AUDIENCE",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_FILE",
    "LOGTO_JWKS_URL",
    "LOGTO_TOKEN_ENDPOINT",
    "LOG_LEVEL",
    "METRICS_ADDR",
    "NONCE_KEY",
    "NONCE_KEY_PREVIOUS",
    "OTEL_*",
    "R2_ACCESS_KEY_ID",
    "R2_BUCKET",
    "R2_ENDPOINT",
    "R2_SECRET_ACCESS_KEY",
    "RELAY_ORIGIN",
    "RUN_MIGRATIONS",
    "SNAPSHOT_PART_SIZE_BYTES",
    "STUN_ADDR",
    "STUN_RATE_LIMIT_BURST_BYTES",
    "STUN_RATE_LIMIT_BYTES_PER_SECOND",
    "STUN_URLS",
    "TRUST_PROXY_CLIENT_ADDRESS",
  ],
  "delino-site#dev": ["PORTLESS", "PORTLESS_*"],
  "sandrun-api#dev": [
    "ADDR",
    "ALLOW_DIRECT_CLIENT_ADDRESS",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "DIRECT_DATABASE_URL",
    "GITHUB_API_ORIGIN",
    "GITHUB_APP_CLIENT_ID",
    "GITHUB_APP_CLIENT_SECRET",
    "GITHUB_APP_ID",
    "GITHUB_APP_PRIVATE_KEY",
    "GITHUB_APP_SLUG",
    "GITHUB_APP_WEBHOOK_SECRET",
    "GITHUB_WEB_ORIGIN",
    "LOGTO_AUDIENCE",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_FILE",
    "LOGTO_JWKS_URL",
    "LOG_LEVEL",
    "METRICS_ADDR",
    "OTEL_*",
    "OWNSAND_API_ORIGIN",
    "PUBLIC_ORIGIN",
    "RECLAIM_LEGACY_OWNSAND_REMOVALS",
    "RUN_MIGRATIONS",
    "SANDRUN_SECRET_KEYS",
    "TRUST_PROXY_CLIENT_ADDRESS",
  ],
  "ownsand-console#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_LOGTO_SCOPES",
    "PUBLIC_OWNSAND_MOCK_API",
  ],
  "sandrun-console#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_LOGTO_SCOPES",
    "PUBLIC_SANDRUN_MOCK_API",
  ],
  "sandcrew-console#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_LOGTO_SCOPES",
    "PUBLIC_SANDCREW_MOCK_API",
  ],
};

// Workspace directories named explicitly or by a single-level workspace glob.
function workspaceDirectories(base, manifest) {
  const entries = parseWorkspaceEntries(manifest.split(/\r?\n/));
  assert.ok(
    entries.length > 0,
    "pnpm-workspace.yaml lists no workspace entries",
  );
  return entries.flatMap(({ directory, glob }) => {
    if (!glob) {
      return [directory];
    }
    const parent = join(base, directory);
    if (!existsSync(parent)) {
      return [];
    }
    return readdirSync(parent, { withFileTypes: true })
      .filter((entry) => entry.isDirectory())
      .map((entry) => `${directory}/${entry.name}`);
  });
}

// Copy only the files that define the workspace graph and the task
// configuration, so the dry run neither needs installed dependencies nor can
// touch the checkout.
function copyTurboConfiguration(
  t,
  manifest = readFileSync(join(root, WORKSPACE_MANIFEST_NAME), "utf8"),
) {
  const cwd = mkdtempSync(join(tmpdir(), "turbo-env-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const copy = (path) => {
    if (!existsSync(join(root, path))) {
      return;
    }
    mkdirSync(dirname(join(cwd, path)), { recursive: true });
    copyFileSync(join(root, path), join(cwd, path));
  };
  for (const path of ["package.json", "turbo.json", "pnpm-lock.yaml"]) {
    copy(path);
  }
  writeFileSync(join(cwd, WORKSPACE_MANIFEST_NAME), manifest);
  for (const directory of workspaceDirectories(root, manifest)) {
    copy(`${directory}/package.json`);
    copy(`${directory}/turbo.json`);
  }
  return cwd;
}

// Run the pinned Turbo as a dry run, which resolves task definitions without
// running any task or needing `pnpm` on PATH.
function dryRunDev(cwd) {
  const result = spawnSync(
    process.execPath,
    [turbo, "run", "dev", "--dry=json"],
    {
      cwd,
      encoding: "utf8",
      env: {
        PATH: dirname(process.execPath),
        HOME: cwd,
        ...shellEnv,
        TURBO_TELEMETRY_DISABLED: "1",
        DO_NOT_TRACK: "1",
        TURBO_NO_UPDATE_NOTIFIER: "1",
      },
    },
  );
  assert.equal(
    result.status,
    0,
    `turbo run dev --dry=json failed: ${result.stderr}${result.error ?? ""}`,
  );
  // Turbo may print warnings, such as a missing local installation, on stderr
  // or stdout, so the JSON document is read from the first opening brace.
  const start = result.stdout.indexOf("{");
  let dry;
  try {
    dry = JSON.parse(result.stdout.slice(start));
  } catch (error) {
    assert.fail(
      `turbo run dev --dry=json did not print JSON: ${error.message}\nstdout: ${result.stdout}\nstderr: ${result.stderr}`,
    );
  }
  return dry;
}

function devTaskProblems(cwd) {
  const dry = dryRunDev(cwd);
  const config = JSON.parse(readFileSync(join(cwd, "turbo.json"), "utf8"));
  const problems = [];
  // Root pass-through entries apply to every task and are separate from each
  // task's resolved passThroughEnv.
  if (config.globalPassThroughEnv?.length > 0) {
    problems.push("Root turbo.json globalPassThroughEnv must be empty");
  }
  if (config.globalEnv?.length > 0) {
    problems.push("Root turbo.json globalEnv must be empty");
  }
  if (dry.envMode !== "strict") {
    problems.push(`envMode is ${dry.envMode}, expected strict`);
  }
  // Turbo lists a `dev` task for every workspace package, and reports the
  // command `<NONEXISTENT>` for a package without a `dev` script, such as a
  // library. Such a task never runs, so the contract does not cover it.
  const tasks = new Map(
    dry.tasks
      .filter((task) => task.command !== "<NONEXISTENT>")
      .map((task) => [task.taskId, task]),
  );
  for (const [taskId, expected] of Object.entries(expectedPassThroughEnv)) {
    const definition = tasks.get(taskId)?.resolvedTaskDefinition;
    if (!definition) {
      problems.push(`${taskId} is missing from the dry run`);
      continue;
    }
    const actual = definition.passThroughEnv ?? null;
    if (JSON.stringify(actual) !== JSON.stringify(expected)) {
      problems.push(
        `${taskId} passThroughEnv is ${JSON.stringify(actual)}, expected ${JSON.stringify(expected)}`,
      );
    }
    if (definition.cache !== false || definition.persistent !== true) {
      problems.push(
        `${taskId} must stay uncached and persistent, got cache=${definition.cache} persistent=${definition.persistent}`,
      );
    }
    if ((definition.env ?? []).length > 0) {
      problems.push(
        `${taskId} must not declare env, which would enter its hash: ${JSON.stringify(definition.env)}`,
      );
    }
  }
  for (const taskId of tasks.keys()) {
    if (!(taskId in expectedPassThroughEnv)) {
      problems.push(`${taskId} is not an expected dev task`);
    }
  }
  return problems;
}

test("dev tasks pass only their documented variables through strict mode", (t) => {
  const cwd = copyTurboConfiguration(t);
  assert.ok(existsSync(join(cwd, "protos/delino/accounts/package.json")));
  assert.deepEqual(devTaskProblems(cwd), []);
});

function replaceAppWorkspaceEntry(manifest, renderEntries) {
  const lines = manifest.split(/\r?\n/);
  const appGlobs = parseWorkspaceEntries(lines).filter(
    ({ directory, glob }) => directory === "apps" && glob,
  );
  assert.equal(appGlobs.length, 1, "expected one apps/* workspace entry");
  const [{ markerLine, scalarLine, indent }] = appGlobs;
  lines.splice(
    markerLine,
    scalarLine - markerLine + 1,
    ...renderEntries(indent),
  );
  return lines.join("\n");
}

test("inline and split workspace app entries preserve the dev task checks", async (t) => {
  const original = readFileSync(join(root, WORKSPACE_MANIFEST_NAME), "utf8");
  const baseline = copyTurboConfiguration(t, original);
  const copiedFiles = (cwd) =>
    globSync(["**/package.json", "**/turbo.json"], { cwd }).sort();
  const expectedFiles = copiedFiles(baseline);
  const formats = {
    inline: (indent, value) => [`${indent}- ${value}`],
    split: (indent, value) => [
      `${indent}- # workspace entry`,
      "",
      `${indent}  # package path`,
      `${indent}  ${value}`,
    ],
  };

  for (const [format, renderEntry] of Object.entries(formats)) {
    await t.test(format, async (t) => {
      const manifest = replaceAppWorkspaceEntry(original, (indent) =>
        renderEntry(indent, "apps/*"),
      );

      for (const glob of ["apps/*", '"apps/*"']) {
        await t.test(`${glob} with a trailing comment`, (t) => {
          const cwd = copyTurboConfiguration(
            t,
            replaceAppWorkspaceEntry(manifest, (indent) =>
              renderEntry(indent, `${glob} # user-facing applications`),
            ),
          );
          assert.deepEqual(copiedFiles(cwd), expectedFiles);
          for (const file of expectedFiles) {
            assert.deepEqual(
              readFileSync(join(cwd, file)),
              readFileSync(join(baseline, file)),
              file,
            );
          }
          assert.deepEqual(devTaskProblems(cwd), []);
        });
      }

      await t.test(
        "an explicit entry reaches dev pass-through validation",
        (t) => {
          const appDirectories = workspaceDirectories(root, manifest).filter(
            (directory) => directory.startsWith("apps/"),
          );
          const cwd = copyTurboConfiguration(
            t,
            replaceAppWorkspaceEntry(manifest, (indent) =>
              appDirectories.flatMap((directory) =>
                renderEntry(
                  indent,
                  directory === "apps/delidev"
                    ? `'${directory}' # desktop app`
                    : directory,
                ),
              ),
            ),
          );
          assert.deepEqual(copiedFiles(cwd), expectedFiles);
          const file = join(cwd, "apps/delidev/turbo.json");
          const config = JSON.parse(readFileSync(file, "utf8"));
          config.tasks.dev.passThroughEnv.push("ADDR");
          writeFileSync(file, JSON.stringify(config));

          assert.deepEqual(devTaskProblems(cwd), [
            'delidev#dev passThroughEnv is ["ADDR","TAURI_DEV_HOST"], expected ["TAURI_DEV_HOST"]',
          ]);
        },
      );
    });
  }
});

test("adding a global pass-through entry fails and names the root setting", (t) => {
  const cwd = copyTurboConfiguration(t);
  const file = join(cwd, "turbo.json");
  const config = JSON.parse(readFileSync(file, "utf8"));
  config.globalPassThroughEnv = ["ADDR"];
  writeFileSync(file, JSON.stringify(config));

  assert.deepEqual(devTaskProblems(cwd), [
    "Root turbo.json globalPassThroughEnv must be empty",
  ]);
});

test("adding a global env entry fails and names the root setting", (t) => {
  const cwd = copyTurboConfiguration(t);
  const file = join(cwd, "turbo.json");
  const config = JSON.parse(readFileSync(file, "utf8"));
  config.globalEnv = ["ADDR"];
  writeFileSync(file, JSON.stringify(config));

  assert.deepEqual(devTaskProblems(cwd), [
    "Root turbo.json globalEnv must be empty",
  ]);
});

test("removing a pass-through entry fails and names the dev task", async (t) => {
  for (const { path, entry, taskId } of [
    {
      path: "servers/accounts-api/turbo.json",
      entry: "ADDR",
      taskId: "accounts-api#dev",
    },
    {
      path: "servers/accounts-api/turbo.json",
      entry: "LOG_LEVEL",
      taskId: "accounts-api#dev",
    },
    {
      path: "servers/ownsand-api/turbo.json",
      entry: "RELAY_ORIGIN",
      taskId: "ownsand-api#dev",
    },
    {
      path: "apps/delino-accounts/turbo.json",
      entry: "PUBLIC_API_ORIGIN",
      taskId: "delino-accounts#dev",
    },
    {
      path: "apps/ownsand/turbo.json",
      entry: "PUBLIC_OWNSAND_MOCK_API",
      taskId: "ownsand-console#dev",
    },
    {
      path: "apps/delino-docs/turbo.json",
      entry: "PORTLESS",
      taskId: "delino-docs#dev",
    },
    {
      path: "apps/delino-site/turbo.json",
      entry: "PORTLESS_*",
      taskId: "delino-site#dev",
    },
  ]) {
    await t.test(`${path} without ${entry}`, (t) => {
      const cwd = copyTurboConfiguration(t);
      const file = join(cwd, path);
      const config = JSON.parse(readFileSync(file, "utf8"));
      config.tasks.dev.passThroughEnv = config.tasks.dev.passThroughEnv.filter(
        (name) => name !== entry,
      );
      writeFileSync(file, JSON.stringify(config));
      const problems = devTaskProblems(cwd);
      assert.ok(
        problems.some((problem) => problem.startsWith(taskId)),
        `expected a problem for ${taskId}, got ${JSON.stringify(problems)}`,
      );
    });
  }
});
