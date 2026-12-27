// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import { main } from "./bash-run.mjs";

function finding(title, overrides = {}) {
  return {
    title,
    area: "Console",
    proof: "Test",
    severity: 2,
    steps: "Open the menu",
    expected: "Show the menu",
    actual: "No menu",
    evidence: "Zero menu items",
    source: "docs/repository-qa-contract.md:1",
    ...overrides,
  };
}

function match({ marker, title }, index) {
  const key = "AI-" + (index + 1);
  return {
    marker,
    title,
    key,
    status: "Triage",
    url: "https://linear.app/delinoio/issue/" + key,
  };
}

function start(t, ...args) {
  const run = main(["start", ...args]);
  t.after(() => rmSync(run, { recursive: true, force: true }));
  const input = join(run, "batch.jsonl");
  function submit(command, rows) {
    writeFileSync(input, rows.map((row) => JSON.stringify(row)).join("\n"));
    return main([command, run, input]);
  }
  return {
    run,
    status: main(["status", run]),
    accept: (...rows) => submit("accept", rows),
    finish: (...args) => main(["finish", run, ...args]),
    reconcile: (...rows) => submit("reconcile", rows),
    read: (file) => readFileSync(join(run, file), "utf8"),
  };
}

test("the default run stops after one hour and preserves the original deadline", (t) => {
  let now = 100000;
  t.mock.method(Date, "now", () => now);
  const { status, accept, finish } = start(t);
  assert.equal(status.count, 500);
  assert.equal(status.secondsLeft, 3600);
  assert.equal(status.workers, 12);
  accept(finding("restore menu"));
  now += 3600000;
  const late = accept(finding("another finding"));
  assert.equal(late.accepted, 1);
  assert.deepEqual(late.newDrafts, []);
  assert.equal(finish().stop, "time");
});

test("a count replaces the default limits and applies across batches", (t) => {
  const { status, accept, finish } = start(t, "--count", "2");
  assert.equal(status.deadline, null);
  accept(finding("restore menu"));
  const result = accept(
    finding("Restore   MENU"),
    finding("repair search"),
    finding("excess"),
  );
  assert.equal(result.stop, "count");
  assert.equal(result.accepted, 2);
  assert.deepEqual(result.newDrafts.map((draft) => draft.title), [
    "console: repair search",
  ]);
  assert.ok(finish().frozen);
  assert.throws(() => accept(finding("late result")), /frozen/u);
});

test("custom conditions require an explicit stop and reviewed evidence", (t) => {
  const { status, accept, finish } = start(t, "--until", "journeys covered");
  assert.equal(status.count, null);
  assert.equal(status.deadline, null);
  assert.throws(
    () => accept(finding("untested", { proof: "Code" })),
    /evidence/u,
  );
  assert.throws(
    () =>
      accept(
        finding("bad source", { source: "docs/repository-qa-contract.md:0" }),
      ),
    /source line/u,
  );
  assert.throws(() => finish(), /reason/u);
  assert.equal(finish("--reason", "covered").stop, "covered");
});

test("the register preserves the issue format and escapes spreadsheet cells", (t) => {
  const { status, accept, finish, read } = start(
    t,
    "--duration",
    "1h",
    "--count",
    "1",
    "--workers",
    "4",
  );
  assert.equal(status.workers, 4);
  assert.equal(status.deadline - status.started, 3600);
  accept(
    finding("restore menu", {
      area: "Gateway Cloud",
      proof: "browser",
      evidence: '=formula, "one"\nnext line',
    }),
  );
  assert.equal(finish().stop, "count");
  const draft = JSON.parse(read("drafts.jsonl"));
  assert.equal(draft.marker, status.run + "/BB-001");
  assert.equal(draft.title, "delino-gateway-cloud: restore menu");
  assert.deepEqual(draft.description.match(/^## .+$/gmu), [
    "## Summary",
    "## Evidence",
    "## Current Gap",
    "## Proposed Scope",
    "## Acceptance Criteria",
    "## Test Scenarios",
    "## Out of Scope",
  ]);
  assert.match(draft.description, /Local browser with QA data/u);
  assert.ok(read("findings.csv").includes(`"'=formula, ""one""\nnext line"`));
});

test("each new draft can be verified before the next admission and finish", (t) => {
  const { run, accept, finish, read, reconcile } = start(t, "--count", "2");
  const first = accept(finding("restore menu"));
  assert.equal(first.frozen, false);
  assert.equal(first.stop, null);
  const [menu] = first.newDrafts;
  const verified = match(menu, 0);
  assert.deepEqual(reconcile(verified), { verified: 1, unmatched: 0 });
  assert.deepEqual(accept(finding("Restore MENU")).newDrafts, []);

  const last = accept(finding("repair search"));
  assert.equal(last.stop, "count");
  assert.equal(last.frozen, false);
  const [search] = last.newDrafts;
  // Recover the draft even if the coordinator lost the accept response.
  assert.deepEqual(reconcile(verified), { verified: 1, unmatched: 1 });
  assert.deepEqual(JSON.parse(read("unmatched.jsonl")), search);
  const second = match(search, 1);
  assert.throws(() => reconcile(second), /lost/u);
  assert.deepEqual(reconcile(verified, second), { verified: 2, unmatched: 0 });
  const index = read("linear.csv");
  assert.ok(finish().frozen);
  assert.deepEqual(read("drafts.jsonl").trim().split("\n").map(JSON.parse), [
    menu,
    search,
  ]);
  assert.deepEqual(reconcile(verified, second), { verified: 2, unmatched: 0 });
  assert.equal(read("linear.csv"), index);
  writeFileSync(join(run, "drafts.jsonl"), "");
  assert.throws(() => reconcile(verified, second), /frozen register/u);
  rmSync(join(run, "drafts.jsonl"));
  assert.throws(() => reconcile(verified, second), /drafts.jsonl/u);
});

test("resume validates remote matches and preserves earlier mappings", (t) => {
  const { status, accept, finish, read, reconcile } = start(
    t,
    "--duration",
    "5m",
  );
  assert.equal(status.count, null);
  accept(finding('restore menu, including "More"'), finding("repair search"));
  finish("--reason", "covered");
  const [first, second] = read("drafts.jsonl")
    .trim()
    .split("\n")
    .map(JSON.parse)
    .map(match);
  assert.equal(reconcile(first).unmatched, 1);
  assert.equal(JSON.parse(read("unmatched.jsonl")).marker, second.marker);
  assert.throws(() => reconcile(second), /lost/u);
  assert.throws(() => reconcile(first, first), /duplicate/u);
  assert.throws(
    () => reconcile(first, { ...second, key: first.key }),
    /duplicate/u,
  );
  assert.throws(() => reconcile({ ...first, key: "ENG-1" }), /team/u);
  assert.throws(() => reconcile({ ...first, status: "Backlog" }), /status/u);
  assert.throws(() => reconcile({ ...first, url: second.url }), /URL/u);
  assert.deepEqual(reconcile(second, first), { verified: 2, unmatched: 0 });
  assert.equal(read("unmatched.jsonl"), "");
});
