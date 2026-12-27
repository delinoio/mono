// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { test } from "node:test";
import { summarize } from "./qa/report.mjs";
import { parseBashArgs } from "./qa/run.mjs";

test("Bug Bash defaults to Luna with xhigh effort for every area", () => {
  assert.deepEqual(parseBashArgs([]), {
    areas: [
      "console",
      "accounts",
      "ownsand",
      "sandrun",
      "sandcrew",
      "sandflow",
      "gateway",
    ],
    model: "gpt-6-luna",
    reasoningEffort: "xhigh",
  });
});

test("Bug Bash overrides model and effort independently for the selected areas", () => {
  const defaults = parseBashArgs([]);
  assert.deepEqual(parseBashArgs(["--model", "another-model"]), {
    ...defaults,
    model: "another-model",
  });
  assert.deepEqual(parseBashArgs(["--reasoning-effort=high"]), {
    ...defaults,
    reasoningEffort: "high",
  });
  assert.deepEqual(
    parseBashArgs([
      "--product",
      "console",
      "--model=another-model",
      "--reasoning-effort",
      "low",
    ]),
    { areas: ["console"], model: "another-model", reasoningEffort: "low" },
  );
});

test("Bug Bash rejects empty overrides before launching the stack", () => {
  for (const flag of ["--model", "--reasoning-effort"]) {
    assert.throws(() => parseBashArgs([`${flag}=`]), /cannot be empty/);
    assert.throws(() => parseBashArgs([flag, "   "]), /cannot be empty/);
  }
});

function result(overrides = {}, exitCode = 0) {
  return summarize("console", {
    exitCode,
    explore: {
      steps: [{ status: "passed" }],
      findings: [],
      ended: "finished",
      ...overrides,
    },
  });
}
test("A recorded warning keeps an otherwise successful run green", () => {
  assert.equal(result({ findings: [{ kind: "warning" }] }).status, "passed");
  assert.equal(result({ findings: [{ kind: "issue" }] }, 1).status, "issue");
});
test("An absent, interrupted or empty exploration never counts as a pass", () => {
  assert.equal(summarize("console").status, "error");
  assert.equal(result({}, 1).status, "error");
  for (const ended of ["time", "stuck", "skipped", "step-limit", "aborted"])
    assert.equal(result({ ended }).status, "incomplete");
  for (const steps of [[], [{ status: "blocked" }], [{ status: "exhausted" }]])
    assert.equal(result({ steps }).status, "incomplete");
});

test("A finding links to its own screenshot even when a later step ran out of time", () => {
  const run = {
    exitCode: 1,
    explore: {
      steps: [{ status: "passed" }, { status: "exhausted" }],
      ended: "time",
      findings: [{ kind: "issue", artifactId: "proof" }],
    },
    results: [
      {
        attempts: [
          {
            artifacts: [
              { id: "other", kind: "screenshot", path: "other.png" },
              {
                id: "proof",
                kind: "screenshot",
                path: "case/attempt-1/finding.png",
              },
            ],
          },
        ],
      },
    ],
  };
  const summary = summarize("console", run);
  assert.equal(summary.status, "incomplete");
  assert.equal(
    summary.findings[0].evidence,
    "./console/results/case/attempt-1/finding.png",
  );
});
