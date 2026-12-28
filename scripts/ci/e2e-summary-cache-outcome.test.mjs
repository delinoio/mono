// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));

test("the e2e summary reports the outcome of the Turbo remote cache step", async (t) => {
  const workflow = readFileSync(
    join(root, ".github/workflows/ci-e2e.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const job = workflowJob(workflow, "e2e");
  assert.ok(job, "Expected an e2e job");
  assert.match(job, /^ {8}id: turbo-remote-cache$/mu);

  const step = job.split(/^ {6}- name: Record validation result\n/mu)[1];
  assert.ok(step, "Expected a Record validation result step");
  assert.match(step, /^ {8}if: always\(\)$/mu);
  assert.match(
    step,
    /^ {10}REMOTE_CACHE: \$\{\{ steps\.turbo-remote-cache\.outcome \}\}$/mu,
  );
  // The run block is the last part of the last step of the job.
  const script = step.split(/^ {8}run: \|\n/mu)[1].replaceAll(/^ {10}/gmu, "");

  for (const outcome of ["success", "failure", "skipped"]) {
    await t.test(outcome, (t) => {
      const dir = mkdtempSync(join(tmpdir(), "e2e-summary-"));
      t.after(() => rmSync(dir, { recursive: true, force: true }));
      const file = join(dir, "summary.md");
      const result = spawnSync("bash", ["-c", script], {
        env: {
          PATH: process.env.PATH,
          GITHUB_STEP_SUMMARY: file,
          RESULT: "success",
          AGENT_TESTS: "included",
          COMPARISON_BASE: "base-rev",
          COMPARISON_HEAD: "head-rev",
          REMOTE_CACHE: outcome,
        },
        encoding: "utf8",
      });
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(readFileSync(file, "utf8").trimEnd().split("\n"), [
        "Comparison: base-rev..head-rev",
        "Commands: pnpm install --frozen-lockfile --ignore-scripts; e2e-web install chromium --with-deps",
        "Agent-tagged tests: included",
        `Turbo remote cache: ${outcome}`,
        "Result: success",
        "Scope: the selected suite group in headless Chromium against development servers. The delino-docs and other groups also build Delino Docs and Delino Site with isolated production Rspress settings and check Markdown discovery, unless the Result line reports a failure or cancellation. Cloudflare Pages deployment, account and release acceptance: not performed.",
      ]);
    });
  }

  // The scope line describes the selected suites. It must not replace the
  // job result, so a failed or cancelled job keeps its own Result line.
  for (const result of ["success", "failure", "cancelled"]) {
    await t.test(`result ${result}`, (t) => {
      const dir = mkdtempSync(join(tmpdir(), "e2e-summary-"));
      t.after(() => rmSync(dir, { recursive: true, force: true }));
      const file = join(dir, "summary.md");
      const run = spawnSync("bash", ["-c", script], {
        env: {
          PATH: process.env.PATH,
          GITHUB_STEP_SUMMARY: file,
          RESULT: result,
          COMPARISON_BASE: "base-rev",
          COMPARISON_HEAD: "head-rev",
          REMOTE_CACHE: "success",
        },
        encoding: "utf8",
      });
      assert.equal(run.status, 0, run.stderr);
      const lines = readFileSync(file, "utf8").trimEnd().split("\n");
      assert.ok(lines.includes(`Result: ${result}`));
      const scope = lines.find((line) => line.startsWith("Scope: "));
      assert.match(scope, /isolated production Rspress settings/u);
      assert.match(
        scope,
        /Cloudflare Pages deployment, account and release acceptance: not performed\.$/u,
      );
    });
  }
});
