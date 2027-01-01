// SPDX-License-Identifier: Apache-2.0
//
// Fixtures shared by the planner tests (`plan.test.mjs`,
// `plan-release.test.mjs`, `plan-workspace.test.mjs`, `plan-checks.test.mjs`,
// `plan-workflows.test.mjs`, `plan-events.test.mjs` and `plan-cli.test.mjs`).
// This module is not a test file, so `node --test scripts/ci/*.test.mjs` does
// not collect it.
import { execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";

export const root = fileURLToPath(new URL("../..", import.meta.url));

// The exported planner functions and the fixture helpers run git in this
// process, so they inherit its environment. A developer's global or system Git
// configuration (commit.gpgsign, ...) and the GIT_* variables of an enclosing
// Git hook invocation (GIT_DIR, GIT_INDEX_FILE, ...) must not reach them;
// isolate it before any test runs.
isolateGitEnvironment(process.env);

// Environment for a spawned planner CLI: an isolated copy of the current
// environment, taken at spawn time. Load-time isolation alone cannot cover a
// GIT_* variable set after this module loads, and the production planner
// intentionally honors GIT_DIR. Drops inherited GITHUB_* variables: a
// push-to-main runner sets GITHUB_EVENT_NAME and GITHUB_REF, which would force
// go, fixtures and e2e. Drops inherited CI_BASE so a fixture can leave it unset.
// Windows environment names are case-insensitive, but a copy of `process.env`
// keeps their original spelling (`Github_ref`), so both filters ignore case
// there and stay case-sensitive elsewhere. `inherited` and `platform` let a
// test exercise either rule on any host.
export function plannerEnvironment(
  extra = {},
  { inherited = process.env, platform = process.platform } = {},
) {
  return {
    ...isolateGitEnvironment(
      Object.fromEntries(
        Object.entries(inherited).filter(([key]) => {
          const name = platform === "win32" ? key.toUpperCase() : key;
          return name !== "CI_BASE" && !name.startsWith("GITHUB_");
        }),
      ),
      platform,
    ),
    ...extra,
  };
}

export function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), "ci-plan-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const git = (...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  git("init", "--quiet");
  git("config", "user.name", "CI fixture");
  git("config", "user.email", "fixture@example.invalid");
  git("config", "core.hooksPath", ".no-hooks");
  const write = (path, content = "fixture\n") => {
    mkdirSync(dirname(join(cwd, path)), { recursive: true });
    writeFileSync(join(cwd, path), content);
  };
  const commit = () => {
    git("add", ".");
    git("commit", "--quiet", "--allow-empty", "-m", "fixture");
    return git("rev-parse", "HEAD");
  };
  write("LICENSE");
  const base = commit();
  return { cwd, git, write, commit, base };
}

// Git's own `fatal:` line can precede the record, as it does for the
// formatter, so parse the last stderr line.
export function lastStderrRecord(result) {
  const lines = result.stderr.split("\n").filter(Boolean);
  return JSON.parse(lines.at(-1));
}
