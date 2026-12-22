// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));

const fixture = [
  "jobs:",
  "  first:",
  "    timeout-minutes: 5",
  "    outputs:",
  "      id: value",
  "    steps:",
  "      - name: One",
  "  second:",
  "    timeout-minutes: 9",
  "top-level: value",
  "",
].join("\n");

test("a job ends at the next job or top-level key", () => {
  assert.equal(
    workflowJob(fixture, "first"),
    "  first:\n    timeout-minutes: 5\n    outputs:\n      id: value\n" +
      "    steps:\n      - name: One\n",
  );
  assert.equal(
    workflowJob(fixture, "second"),
    "  second:\n    timeout-minutes: 9\n",
  );
  assert.equal(workflowJob(fixture, "third"), undefined);
});

test("standalone comments do not change a deploy.yml job", () => {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  ).replaceAll("\r\n", "\n");
  const jobs = workflow.slice(workflow.indexOf("\njobs:\n"));
  const names = [...jobs.matchAll(/^ {2}([a-z][a-z0-9-]*):\n/gm)].map(
    (match) => match[1],
  );
  assert.ok(names.includes("sign-macos-binaries"));
  const withoutComments = (text) => text.replaceAll(/^ *#.*\n/gm, "");
  for (const indent of [0, 2, 4]) {
    const comment = `${" ".repeat(indent)}# standalone comment\n`;
    for (const name of names) {
      const commented = workflow.replace(
        `\n  ${name}:\n`,
        `\n  ${name}:\n${comment}`,
      );
      assert.notEqual(commented, workflow);
      assert.equal(
        withoutComments(workflowJob(commented, name)),
        withoutComments(workflowJob(workflow, name)),
        `${name} with a comment at indentation ${indent}`,
      );
    }
  }
});

test("a comment does not hide a missing timeout or output", () => {
  const commented = fixture.replace("  first:\n", "  first:\n  # comment\n");
  for (const [line, pattern] of [
    ["    timeout-minutes: 5\n", /^ {4}timeout-minutes: \d+$/m],
    ["      id: value\n", /^ {6}id: value$/m],
  ]) {
    assert.match(workflowJob(commented, "first"), pattern);
    assert.doesNotMatch(
      workflowJob(commented.replace(line, ""), "first"),
      pattern,
    );
  }
});
