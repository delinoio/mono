// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, posix } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { workspaceEntries } from "./workspace-manifest.mjs";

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
  "@apps/gateway#dev": null,
  "@apps/lino#dev": ["TAURI_DEV_HOST"],
  "@delino-gateway/gateway#dev": [
    "ADDR",
    "AUDIT_TTL",
    "DATABASE_URL",
    "HYBRID",
    "HYBRID_SIGNING_KEY",
    "HYBRID_TOKEN",
    "IDEMPOTENCY_TTL",
    "MASTER_KEY",
    "MODELS_DEV_URL",
    "OIDC_CLIENT_ID",
    "OIDC_ISSUER",
    "OPENAI_BILLING",
    "OTEL_EXPORTER_OTLP_ENDPOINT",
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_ORIGIN",
    "REQUEST_TTL",
    "SECRET_STORES",
    "STOP_ATTEMPTS",
    "STORE_*",
    "TMPDIR",
    "USAGE_TTL",
    "WEBHOOKS",
  ],
  "@servers/gateway-api#dev": [
    "ACCOUNTS_API_URL",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "LOGTO_ISSUER",
    "LOGTO_M2M_CLIENT_ID",
    "LOGTO_M2M_CLIENT_SECRET",
    "MASTER_KEY",
    "MAX_INSTALLATIONS_PER_USER",
    "MAX_RECEIPTS_PER_INSTALLATION",
    "MODELS_DEV_URL",
    "OTEL_*",
    "PROVIDER_ORIGINS",
    "PUBLIC_ORIGIN",
    "PYROSCOPE_*",
    "SENTRY_*",
    "TMPDIR",
  ],
  "@servers/accounts-api#dev": [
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
    "PRODUCT_ACCESS_CLIENTS",
    "PYROSCOPE_*",
    "RESEND_API_KEY",
    "RUN_MIGRATIONS",
    "SENTRY_*",
    "USAGE_SERVICE_CLIENTS",
    "WEB_ORIGIN",
  ],
  "@apps/accounts#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_PADDLE_CLIENT_TOKEN",
  ],
  "@apps/delidev#dev": ["TAURI_DEV_HOST"],
  // The frontend `dev` scripts run portless, which reads only its own
  // `PORTLESS` and `PORTLESS_*` settings from the shell. portless sets `PORT`
  // for the dev server itself, so `PORT` from the shell must not pass through.
  "@apps/delino-docs#dev": ["PORTLESS", "PORTLESS_*"],
  // Turbo reports the pass-through list sorted.
  "@servers/ownsand-api#dev": [
    "ACCOUNTS_API_ORIGIN",
    "ACCOUNTS_M2M_CLIENT_ID",
    "ACCOUNTS_M2M_CLIENT_SECRET",
    "ACT_FOR_USER_CLIENT_IDS",
    "ADDR",
    "ALLOW_DIRECT_CLIENT_ADDRESS",
    "ALLOW_TEST_RUNTIME_PLACEMENT",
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
    "PYROSCOPE_*",
    "R2_ACCESS_KEY_ID",
    "R2_BUCKET",
    "R2_ENDPOINT",
    "R2_SECRET_ACCESS_KEY",
    "RELAY_ORIGIN",
    "RUN_MIGRATIONS",
    "SANDCREW_CLIENT_ID",
    "SANDFLOW_CLIENT_ID",
    "SANDRUN_CLIENT_ID",
    "SENTRY_*",
    "SNAPSHOT_PART_SIZE_BYTES",
    "STUN_ADDR",
    "STUN_RATE_LIMIT_BURST_BYTES",
    "STUN_RATE_LIMIT_BYTES_PER_SECOND",
    "STUN_URLS",
    "TRUST_PROXY_CLIENT_ADDRESS",
  ],
  "@apps/delino-site#dev": ["PORTLESS", "PORTLESS_*"],
  "@servers/lino-api#dev": [
    "ADDR",
    "DATABASE_URL",
    "HTTPS_PROXY",
    "HTTP_PROXY",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_URL",
    "LOGTO_TOKEN_ENDPOINT",
    "NO_PROXY",
    "OTEL_*",
    "PYROSCOPE_*",
    "RUN_MIGRATIONS",
    "SANDCREW_API_ORIGIN",
    "SANDCREW_M2M_CLIENT_ID",
    "SANDCREW_M2M_CLIENT_SECRET",
    "SENTRY_*",
    "SHARE_LOGTO_APP_ID",
    "SSL_CERT_DIR",
    "SSL_CERT_FILE",
    "TMPDIR",
    "http_proxy",
    "https_proxy",
    "no_proxy",
  ],
  "@servers/sandflow-api#dev": [
    "ACCOUNTS_API_URL",
    "ADDR",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "HTTPS_PROXY",
    "HTTP_PROXY",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_URL",
    "LOGTO_M2M_CLIENT_ID",
    "LOGTO_M2M_CLIENT_SECRET",
    "LOGTO_TOKEN_ENDPOINT",
    "METRICS_ADDR",
    "NO_PROXY",
    "OTEL_*",
    "OWNSAND_API_URL",
    "PYROSCOPE_*",
    "SANDCREW_API_URL",
    "SANDRUN_API_URL",
    "SENTRY_*",
    "SSL_CERT_DIR",
    "SSL_CERT_FILE",
    "TMPDIR",
    "http_proxy",
    "https_proxy",
    "no_proxy",
  ],
  "@servers/sandcrew-api#dev": [
    "ACCOUNTS_API_URL",
    "ADDR",
    "CORS_ORIGINS",
    "DATABASE_URL",
    "ENABLE_OWNSAND_SESSIONS",
    "HTTPS_PROXY",
    "HTTP_PROXY",
    "LOGTO_AUDIENCE",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_URL",
    "LOGTO_TOKEN_ENDPOINT",
    "LOG_LEVEL",
    "METRICS_ADDR",
    "NO_PROXY",
    "OTEL_*",
    "OWNSAND_API_URL",
    "POSTHOG_API_KEY",
    "POSTHOG_HOST",
    "R2_ACCESS_KEY_ID",
    "R2_BUCKET",
    "R2_ENDPOINT",
    "R2_SECRET_ACCESS_KEY",
    "RUN_MIGRATIONS",
    "SANDCREW_SECRET_KEYS",
    "SANDRUN_API_ORIGIN",
    "SANDRUN_M2M_CLIENT_ID",
    "SANDRUN_M2M_CLIENT_SECRET",
    "SSL_CERT_DIR",
    "SSL_CERT_FILE",
    "TMPDIR",
    "VAPID_PRIVATE_KEY",
    "VAPID_PUBLIC_KEY",
    "VAPID_SUBJECT",
    "http_proxy",
    "https_proxy",
    "no_proxy",
  ],
  "@servers/sandrun-api#dev": [
    "ACCOUNTS_API_URL",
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
    "HTTPS_PROXY",
    "HTTP_PROXY",
    "LOGTO_AUDIENCE",
    "LOGTO_ISSUER",
    "LOGTO_JWKS_FILE",
    "LOGTO_JWKS_URL",
    "LOGTO_M2M_CLIENT_ID",
    "LOGTO_M2M_CLIENT_SECRET",
    "LOGTO_TOKEN_ENDPOINT",
    "LOG_LEVEL",
    "METRICS_ADDR",
    "NO_PROXY",
    "OTEL_*",
    "OWNSAND_API_ORIGIN",
    "PUBLIC_ORIGIN",
    "PYROSCOPE_*",
    "RUN_MIGRATIONS",
    "SANDCREW_CLIENT_ID",
    "SANDRUN_SECRET_KEYS",
    "SENTRY_*",
    "SSL_CERT_DIR",
    "SSL_CERT_FILE",
    "TRUST_PROXY_CLIENT_ADDRESS",
    "http_proxy",
    "https_proxy",
    "no_proxy",
  ],
  "@apps/console#dev": [
    "PORTLESS",
    "PORTLESS_*",
    "PUBLIC_API_ORIGIN",
    "PUBLIC_GATEWAY_API_ORIGIN",
    "PUBLIC_LOGTO_APP_ID",
    "PUBLIC_LOGTO_ENDPOINT",
    "PUBLIC_OWNSAND_API_ORIGIN",
    "PUBLIC_SANDCREW_API_ORIGIN",
    "PUBLIC_SANDFLOW_API_ORIGIN",
    "PUBLIC_SANDRUN_API_ORIGIN",
  ],
};

// The Go configuration loader of a server declares the variables that it reads
// as `Env*` constants. Its `dev` task must pass each of them, or a shell value
// is removed before the server starts. A name that the loader passes to a
// lookup as a string literal counts too, so that it cannot escape the check.
const envLoaders = {
  "@servers/accounts-api#dev": "servers/accounts-api/internal/config",
  "@servers/ownsand-api#dev": "servers/ownsand-api/internal/config",
};
const loaderVariablePatterns = [
  /^[ \t]*(?:const[ \t]+)?Env\w*[ \t]*=[ \t]*"([^"]+)"/gm,
  /\b(?:get|lookup|lookupNonEmpty)\((?:lookup,\s*)?"([^"]+)"/g,
];

function loaderSources(base, directory) {
  return readdirSync(join(base, directory))
    .filter((name) => name.endsWith(".go") && !name.endsWith("_test.go"))
    .map((name) => posix.join(directory, name));
}

function loaderVariables(base, directory) {
  const names = loaderSources(base, directory).flatMap((path) => {
    const source = readFileSync(join(base, path), "utf8");
    return loaderVariablePatterns.flatMap((pattern) =>
      [...source.matchAll(pattern)].map(([, name]) => name),
    );
  });
  return [...new Set(names)];
}

// Workspace directories named explicitly or selected by a single-level
// workspace glob in the manifest.
function workspaceDirectories(base, manifest) {
  const { roots, dirs } = workspaceEntries(manifest);
  const directories = [];
  for (const root of roots) {
    const parent = join(base, root);
    if (!existsSync(parent)) {
      continue;
    }
    for (const entry of readdirSync(parent, { withFileTypes: true })) {
      if (entry.isDirectory()) {
        directories.push(`${root}/${entry.name}`);
      }
    }
  }
  return [...directories, ...dirs];
}

// Copy only the files that define the workspace graph and the task
// configuration, so the dry run neither needs installed dependencies nor can
// touch the checkout.
function copyTurboConfiguration(
  t,
  manifest = readFileSync(join(root, "pnpm-workspace.yaml"), "utf8"),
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
  writeFileSync(join(cwd, "pnpm-workspace.yaml"), manifest);
  for (const directory of workspaceDirectories(root, manifest)) {
    copy(`${directory}/package.json`);
    copy(`${directory}/turbo.json`);
  }
  for (const directory of Object.values(envLoaders)) {
    for (const path of loaderSources(root, directory)) {
      copy(path);
    }
  }
  return cwd;
}

// Run the pinned Turbo as a dry run, which resolves task definitions without
// running any task or needing `pnpm` on PATH.
function dryRun(cwd, tasks) {
  const command = `turbo run ${tasks.join(" ")} --dry=json`;
  const result = spawnSync(
    process.execPath,
    [turbo, "run", ...tasks, "--dry=json"],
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
    `${command} failed: ${result.stderr}${result.error ?? ""}`,
  );
  // Turbo may print warnings, such as a missing local installation, on stderr
  // or stdout, so the JSON document is read from the first opening brace.
  const start = result.stdout.indexOf("{");
  let dry;
  try {
    dry = JSON.parse(result.stdout.slice(start));
  } catch (error) {
    assert.fail(
      `${command} did not print JSON: ${error.message}\nstdout: ${result.stdout}\nstderr: ${result.stderr}`,
    );
  }
  return dry;
}

function devTaskProblems(cwd) {
  const dry = dryRun(cwd, ["dev"]);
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
      // A dev task can depend on a finite build, such as the Gateway console.
      .filter((task) => task.task === "dev" && task.command !== "<NONEXISTENT>")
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
  for (const [taskId, directory] of Object.entries(envLoaders)) {
    const passed =
      tasks.get(taskId)?.resolvedTaskDefinition.passThroughEnv ?? [];
    const variables = loaderVariables(cwd, directory);
    if (variables.length === 0) {
      problems.push(`${directory} declares no environment variable`);
    }
    for (const name of variables) {
      if (!passed.some((pattern) => posix.matchesGlob(name, pattern))) {
        problems.push(
          `${taskId} does not pass ${name}, which the loader in ${directory} reads`,
        );
      }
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

// Formats a workspace package entry as inline or split YAML, with an optional
// trailing comment.
function packageEntry(scalar, { split = false, comment } = {}) {
  const suffix = comment === undefined ? "" : ` # ${comment}`;
  return split ? `  -\n    ${scalar}${suffix}` : `  - ${scalar}${suffix}`;
}

// Returns `manifest` with its packages block replaced by `entries`, so fixture
// mutations do not depend on the line spelling of the committed entries.
function replaceWorkspaceEntries(manifest, entries) {
  const lines = manifest.split(/\r?\n/);
  const start = lines.findIndex((line) => line.trimEnd() === "packages:");
  assert.notEqual(start, -1, "pnpm-workspace.yaml has no packages block");
  let end = start + 1;
  while (end < lines.length) {
    const line = lines[end];
    // Blank lines, comments at any indentation and indented entries belong to
    // the packages block. A column-zero key ends it.
    if (/^\s*(?:#.*)?$/.test(line) || /^\s/.test(line)) {
      end++;
      continue;
    }
    break;
  }
  // Keep the separator between the packages block and the next section.
  while (end > start + 1 && /^\s*(?:#.*)?$/.test(lines[end - 1])) {
    end--;
  }
  return [...lines.slice(0, start + 1), ...entries, ...lines.slice(end)].join(
    "\n",
  );
}

// Replaces the `apps/*` entry of `manifest` with `appEntries` and writes every
// other workspace entry inline, keeping the rest of the manifest intact.
function manifestWithAppEntries(manifest, appEntries) {
  const { roots, dirs } = workspaceEntries(manifest);
  const entries = roots.flatMap((root) =>
    root === "apps" ? appEntries : [packageEntry(`${root}/*`)],
  );
  entries.push(...dirs.map((directory) => packageEntry(directory)));
  return replaceWorkspaceEntries(manifest, entries);
}

// The repository-relative paths copied into a fixture directory.
function copiedFiles(directory) {
  return readdirSync(directory, { recursive: true }).sort();
}

test("workspace glob comments preserve the app configs and dev tasks", async (t) => {
  const manifest = readFileSync(join(root, "pnpm-workspace.yaml"), "utf8");
  const expectedFiles = copiedFiles(copyTurboConfiguration(t, manifest));
  const entries = [
    ["apps/*", packageEntry("apps/*", { comment: "user-facing applications" })],
    [
      '"apps/*"',
      packageEntry('"apps/*"', { comment: "user-facing applications" }),
    ],
    [
      "split apps/*",
      packageEntry("apps/*", {
        split: true,
        comment: "user-facing applications",
      }),
    ],
    [
      "split 'apps/*'",
      packageEntry("'apps/*'", {
        split: true,
        comment: "user-facing applications",
      }),
    ],
  ];
  for (const [name, entry] of entries) {
    await t.test(name, (t) => {
      const cwd = copyTurboConfiguration(
        t,
        manifestWithAppEntries(manifest, [entry]),
      );
      assert.deepEqual(copiedFiles(cwd), expectedFiles);
      for (const directory of [
        "apps/delidev",
        "apps/accounts",
        "apps/delino-docs",
        "apps/delino-site",
        "apps/gateway",
        "apps/console",
      ]) {
        for (const file of ["package.json", "turbo.json"]) {
          const path = `${directory}/${file}`;
          assert.deepEqual(
            readFileSync(join(cwd, path)),
            readFileSync(join(root, path)),
            path,
          );
        }
      }
      assert.deepEqual(devTaskProblems(cwd), []);
    });
  }
});

test("an explicit workspace entry reaches dev pass-through validation", async (t) => {
  const manifest = readFileSync(join(root, "pnpm-workspace.yaml"), "utf8");
  const appDirectories = workspaceDirectories(root, manifest).filter(
    (directory) => directory.startsWith("apps/"),
  );
  for (const split of [false, true]) {
    await t.test(split ? "split entries" : "inline entries", (t) => {
      const entries = appDirectories.map((directory) =>
        directory === "apps/delidev"
          ? packageEntry(`'${directory}'`, { split, comment: "desktop app" })
          : packageEntry(directory, { split }),
      );
      const cwd = copyTurboConfiguration(
        t,
        manifestWithAppEntries(manifest, entries),
      );
      const file = join(cwd, "apps/delidev/turbo.json");
      const config = JSON.parse(readFileSync(file, "utf8"));
      config.tasks.dev.passThroughEnv.push("ADDR");
      writeFileSync(file, JSON.stringify(config));

      assert.deepEqual(devTaskProblems(cwd), [
        '@apps/delidev#dev passThroughEnv is ["ADDR","TAURI_DEV_HOST"], expected ["TAURI_DEV_HOST"]',
      ]);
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
      taskId: "@servers/accounts-api#dev",
    },
    {
      path: "servers/accounts-api/turbo.json",
      entry: "LOG_LEVEL",
      taskId: "@servers/accounts-api#dev",
    },
    {
      path: "servers/ownsand-api/turbo.json",
      entry: "RELAY_ORIGIN",
      taskId: "@servers/ownsand-api#dev",
    },
    {
      path: "apps/accounts/turbo.json",
      entry: "PUBLIC_API_ORIGIN",
      taskId: "@apps/accounts#dev",
    },
    {
      path: "apps/console/turbo.json",
      entry: "PUBLIC_OWNSAND_API_ORIGIN",
      taskId: "@apps/console#dev",
    },
    {
      path: "apps/delino-docs/turbo.json",
      entry: "PORTLESS",
      taskId: "@apps/delino-docs#dev",
    },
    {
      path: "apps/delino-site/turbo.json",
      entry: "PORTLESS_*",
      taskId: "@apps/delino-site#dev",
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

test("a loader variable that a dev task does not pass fails and names both", async (t) => {
  const directory = "servers/accounts-api/internal/config";
  const problem = (name) =>
    `@servers/accounts-api#dev does not pass ${name}, which the loader in ${directory} reads`;

  await t.test("a new variable in the loader", (t) => {
    const cwd = copyTurboConfiguration(t);
    writeFileSync(
      join(cwd, directory, "added.go"),
      'package config\n\nconst EnvNewSetting = "NEW_SETTING"\n',
    );
    assert.deepEqual(devTaskProblems(cwd), [problem("NEW_SETTING")]);
  });

  await t.test("a new literal read in the loader", (t) => {
    const cwd = copyTurboConfiguration(t);
    writeFileSync(
      join(cwd, directory, "added.go"),
      'package config\n\nvar value = get("LITERAL_SETTING")\n',
    );
    assert.deepEqual(devTaskProblems(cwd), [problem("LITERAL_SETTING")]);
  });

  await t.test("a variable of the ownsand-api loader", (t) => {
    const cwd = copyTurboConfiguration(t);
    const file = join(cwd, "servers/ownsand-api/turbo.json");
    const config = JSON.parse(readFileSync(file, "utf8"));
    config.tasks.dev.passThroughEnv = config.tasks.dev.passThroughEnv.filter(
      (name) => name !== "SANDRUN_CLIENT_ID",
    );
    writeFileSync(file, JSON.stringify(config));
    const missing =
      "@servers/ownsand-api#dev does not pass SANDRUN_CLIENT_ID, which the loader in servers/ownsand-api/internal/config reads";
    const problems = devTaskProblems(cwd);
    assert.ok(problems.includes(missing), JSON.stringify(problems));
  });

  await t.test("a removed pass-through entry", (t) => {
    const cwd = copyTurboConfiguration(t);
    const file = join(cwd, "servers/accounts-api/turbo.json");
    const config = JSON.parse(readFileSync(file, "utf8"));
    config.tasks.dev.passThroughEnv = config.tasks.dev.passThroughEnv.filter(
      (name) => name !== "PRODUCT_ACCESS_CLIENTS",
    );
    writeFileSync(file, JSON.stringify(config));
    const problems = devTaskProblems(cwd);
    assert.ok(
      problems.includes(problem("PRODUCT_ACCESS_CLIENTS")),
      JSON.stringify(problems),
    );
  });
});

// The files outside its package that a cached task reads. Without a declared
// input, Turbo restores the earlier result of the task after they change.
const licenseTexts = "apps/delidev/license-texts";
// The e2e support modules that the TypeScript tasks of both Rspress sites
// compile.
const rspressE2eSupport = "scripts/dev/rspress-e2e";
const rspressE2eModules = readdirSync(join(root, rspressE2eSupport)).map(
  (name) => `${rspressE2eSupport}/${name}`,
);
const externalReads = {
  "@apps/delino-docs#test": [
    "docs/servers-delino-gateway-contract.md",
    "oss-servers/gateway/OPERATIONS.md",
  ],
  "@apps/delino-docs#typecheck": rspressE2eModules,
  "@apps/delino-site#typecheck": rspressE2eModules,
  "@apps/console#test": ["oss-servers/gateway/managed.go"],
  "@apps/lino#build": [
    "apps/delidev/third-party-licenses.mjs",
    ...readdirSync(join(root, licenseTexts)).map(
      (name) => `${licenseTexts}/${name}`,
    ),
  ],
  "@apps/lino#test": ["apps/delidev/tauri-arguments.mjs"],
  "@apps/lino#typecheck": ["apps/delidev/third-party-licenses.mjs"],
};

test("cached tasks declare the files that they read outside their package", (t) => {
  const dry = dryRun(copyTurboConfiguration(t), ["build", "typecheck", "test"]);
  for (const [taskId, files] of Object.entries(externalReads)) {
    const task = dry.tasks.find((entry) => entry.taskId === taskId);
    assert.ok(task, taskId);
    // Turbo reports each input relative to the package directory.
    const patterns = (task.resolvedTaskDefinition.inputs ?? []).map((input) =>
      posix.join(task.directory, input),
    );
    for (const file of files) {
      assert.ok(existsSync(join(root, file)), file);
      assert.ok(
        patterns.some((pattern) => posix.matchesGlob(file, pattern)),
        `${taskId} must declare ${file} as an input`,
      );
    }
  }
});

// The repository-root files that a real API suite of an app imports, directly or
// through another module. Its `tsconfig.json` compiles the suite, so the
// TypeScript tasks of the app read them.
function realApiSuiteImports(directory) {
  const pending = [
    `${directory}/e2e-api.config.ts`,
    ...readdirSync(join(root, directory, "e2e-api"), { recursive: true })
      .filter((name) => /\.tsx?$/.test(name))
      .map((name) => posix.join(directory, "e2e-api", name)),
  ];
  const seen = new Set();
  while (pending.length > 0) {
    const file = pending.pop();
    if (seen.has(file)) continue;
    assert.ok(existsSync(join(root, file)), file);
    seen.add(file);
    const source = readFileSync(join(root, file), "utf8");
    for (const [, specifier] of source.matchAll(
      /(?:from|import)\s*\(?\s*["'](\.\.?\/[^"']+)["']/g,
    )) {
      pending.push(posix.join(posix.dirname(file), specifier));
    }
  }
  return [...seen].filter((file) => !file.startsWith(`${directory}/`));
}

test("TypeScript tasks declare the files that real API suites import from outside their app", (t) => {
  const manifest = readFileSync(join(root, "pnpm-workspace.yaml"), "utf8");
  const suites = workspaceDirectories(root, manifest).flatMap((directory) => {
    const roots = [directory];
    if (directory === "apps/console") {
      for (const name of readdirSync(join(root, directory, "products")))
        roots.push(`${directory}/products/${name}`);
    }
    return roots
      .filter((suite) => existsSync(join(root, suite, "e2e-api.config.ts")))
      .map((suite) => ({ directory, suite }));
  });
  assert.ok(suites.length > 0, "no app has a real API suite");
  const dry = dryRun(copyTurboConfiguration(t), ["typecheck", "lint"]);
  for (const { directory, suite } of suites) {
    const { name, scripts } = JSON.parse(
      readFileSync(join(root, directory, "package.json"), "utf8"),
    );
    const files = realApiSuiteImports(suite);
    assert.ok(files.length > 0, `${directory} imports nothing from outside`);
    for (const script of ["typecheck", "lint"]) {
      if (!scripts[script]) continue;
      const taskId = `${name}#${script}`;
      const task = dry.tasks.find((entry) => entry.taskId === taskId);
      assert.ok(task, taskId);
      // Turbo reports each input relative to the package directory.
      const patterns = (task.resolvedTaskDefinition.inputs ?? []).map((input) =>
        posix.join(task.directory, input),
      );
      for (const file of files) {
        assert.ok(
          patterns.some((pattern) => posix.matchesGlob(file, pattern)),
          `${taskId} must declare ${file} as an input`,
        );
      }
    }
  }
});
