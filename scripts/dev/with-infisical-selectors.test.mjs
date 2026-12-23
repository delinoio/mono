// SPDX-License-Identifier: Apache-2.0
// Project selection of the development export when the shell holds a selector
// for another project.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import test from "node:test";

import { ProjectConfigFile } from "./with-infisical.mjs";

const posixOnly = {
  skip: process.platform === "win32" && "needs a POSIX CLI fixture",
};

const linkedProject = "fixture-linked";
const folder = "/apps/example";

// Selectors that a shell can keep from other work. The CLI prefers each of
// them over the project configuration.
const inheritedSelectors = {
  INFISICAL_PROJECT_ID: "fixture-inherited",
  INFISICAL_TOKEN: "fixture-inherited-token",
  INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN: "fixture-inherited-access-token",
  INFISICAL_API_URL: "https://inherited.example",
  TOKEN: "fixture-inherited-legacy-token",
};

// A fake `infisical export` that resolves the project as the CLI does: a
// selector from the environment wins over the linked project of the working
// directory. It reports the project and the folder as exported variables.
const fakeInfisical = `#!/usr/bin/env node
const { readFileSync, writeFileSync } = require("node:fs");
const selectors = Object.keys(process.env).filter((name) =>
  /^(INFISICAL_|TOKEN$)/.test(name),
);
const linked = /^workspaceId: (.+)$/m.exec(
  readFileSync(".infisical.yaml", "utf8"),
)[1];
const project =
  process.env.INFISICAL_PROJECT_ID ??
  (selectors.length ? "selected-by-" + selectors[0] : linked);
const value = (name) =>
  process.argv.find((argument) => argument.startsWith(name + "="))?.split("=")[1];
writeFileSync(process.env.FAKE_INFISICAL_SEEN, JSON.stringify(selectors));
process.stdout.write(
  JSON.stringify([
    { key: "DEV_PROJECT", value: project },
    { key: "DEV_SOURCE", value: value("--env") + ":" + value("--path") },
  ]),
);
`;

const devCommand = `import { writeFileSync } from "node:fs";
const names = [
  "DEV_PROJECT",
  "DEV_SOURCE",
  ${Object.keys(inheritedSelectors)
    .map((name) => JSON.stringify(name))
    .join(", ")},
];
writeFileSync(
  process.env.DEV_COMMAND_OUT,
  JSON.stringify(
    Object.fromEntries(names.map((name) => [name, process.env[name] ?? null])),
  ),
);
`;

// Runs the launcher from a package directory of a repository-like fixture, as
// a package `dev` script does, and returns what the command and CLI received.
function launch(t, { configured, env }) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "infisical-select-")));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  for (const file of ["dev/with-infisical.mjs", "ci/workspace-node.mjs"]) {
    const target = join(root, "scripts", file);
    mkdirSync(dirname(target), { recursive: true });
    copyFileSync(new URL(`../${file}`, import.meta.url), target);
  }
  if (configured) {
    writeFileSync(
      join(root, ProjectConfigFile.Yaml),
      `workspaceId: ${linkedProject}\n`,
    );
  }
  const bin = join(root, "bin");
  mkdirSync(bin);
  // The fake CLI uses require(), also when TMPDIR is inside a module package.
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  writeFileSync(join(bin, "infisical"), fakeInfisical);
  chmodSync(join(bin, "infisical"), 0o755);
  const packageDir = join(root, "apps", "example");
  mkdirSync(packageDir, { recursive: true });
  writeFileSync(join(packageDir, "dev-command.mjs"), devCommand);
  const out = join(root, "command.json");
  const seen = join(root, "cli.json");
  const result = spawnSync(
    process.execPath,
    [
      join(root, "scripts", "dev", "with-infisical.mjs"),
      `--path=${folder}`,
      "--",
      process.execPath,
      "dev-command.mjs",
    ],
    {
      cwd: packageDir,
      encoding: "utf8",
      timeout: 10_000,
      env: {
        PATH: [bin, dirname(process.execPath)].join(delimiter),
        HOME: root,
        DEV_COMMAND_OUT: out,
        FAKE_INFISICAL_SEEN: seen,
        ...env,
      },
    },
  );
  assert.equal(result.status, 0, result.stderr);
  return {
    command: JSON.parse(readFileSync(out, "utf8")),
    cliSelectors: existsSync(seen)
      ? JSON.parse(readFileSync(seen, "utf8"))
      : null,
  };
}

test(
  "a direct launch exports the linked project like a Turbo launch",
  posixOnly,
  (t) => {
    const direct = launch(t, { configured: true, env: inheritedSelectors });
    // Turbo strict mode starts the launcher without these variables.
    const turbo = launch(t, { configured: true, env: {} });

    for (const [name, result] of Object.entries({ direct, turbo })) {
      assert.deepEqual(result.cliSelectors, [], name);
      assert.equal(result.command.DEV_PROJECT, linkedProject, name);
      assert.equal(result.command.DEV_SOURCE, `dev:${folder}`, name);
    }
    // Only the CLI loses the selectors; the command keeps the shell's values.
    for (const [name, value] of Object.entries(inheritedSelectors)) {
      assert.equal(direct.command[name], value, name);
    }
  },
);

test(
  "a checkout without a linked project starts with the inherited environment",
  posixOnly,
  (t) => {
    const { command, cliSelectors } = launch(t, {
      configured: false,
      env: inheritedSelectors,
    });
    assert.equal(cliSelectors, null, "the CLI must not run");
    assert.equal(command.DEV_PROJECT, null);
    for (const [name, value] of Object.entries(inheritedSelectors)) {
      assert.equal(command[name], value, name);
    }
  },
);
