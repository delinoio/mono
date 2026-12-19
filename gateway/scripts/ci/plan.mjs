// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { changedFormatFiles } from "./format-changed.mjs";

const fixtureInputs = new Set([
  ".nvmrc",
  "package.json",
  "pnpm-lock.yaml",
  "pnpm-workspace.yaml",
  "rstack.config.ts",
  "lefthook.yml",
  "turbo.json",
  "servers/delino-gateway/package.json",
  "servers/delino-gateway/turbo.json",
  "scripts/install-git-hooks.sh",
]);

export function plan(cwd, base, head) {
  // Reuse the formatter's revision validation and literal-path selection.
  const format = changedFormatFiles(cwd, base, head).length > 0;
  const paths = execFileSync(
    "git",
    ["diff", "--name-only", "--no-renames", "-z", base, head, "--"],
    { cwd, encoding: "utf8" },
  ).split("\0");
  const shared = paths.some(
    (path) =>
      path === ".github/workflows/CI.yml" || path.startsWith("scripts/ci/"),
  );
  // Browser assets are compiled into the binary. Protocol edits can affect
  // both the console and the generated Go clients, even on a deletion.
  const client = paths.some(
    (path) =>
      /^(apps|protos)\/delino-gateway\//u.test(path) && !path.endsWith(".md"),
  );
  const fixtures =
    shared || client || paths.some((path) => fixtureInputs.has(path));
  const runtime =
    shared ||
    client ||
    paths.some(
      (path) =>
        path.endsWith(".go") ||
        path === "go.mod" ||
        path === "go.sum" ||
        (/^(cmds|servers|packaging)\/delino-gateway\//u.test(path) &&
          !path.endsWith(".md")),
    );
  return { quality: format || fixtures, format, fixtures, runtime };
}

export function main(env = process.env, cwd = process.cwd()) {
  const result = plan(cwd, env.CI_BASE, env.CI_HEAD);
  const record = {
    event: "ci_plan",
    validationRevision: execFileSync("git", ["rev-parse", "HEAD"], {
      cwd,
      encoding: "utf8",
    }).trim(),
    base: env.CI_BASE,
    head: env.CI_HEAD,
    ...result,
  };
  console.log(JSON.stringify(record));
  appendFileSync(
    env.GITHUB_OUTPUT,
    Object.entries(result)
      .map(([key, value]) => `${key}=${value}\n`)
      .join(""),
  );
  appendFileSync(
    env.GITHUB_STEP_SUMMARY,
    `CI plan: ${JSON.stringify(record)}\n`,
  );
}

if (
  process.argv[1] &&
  resolve(process.argv[1]) === fileURLToPath(import.meta.url)
) {
  main();
}
