// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import { main } from "./dispatch.mjs";

const cost = { cpu: 1, memoryGiB: 2, diskGiB: 3, tags: [] };
function issue(id, priority = 3, overrides = {}) {
  return {
    kind: "issue",
    id,
    team: "AI",
    state: "Todo",
    priority,
    createdAt: "2026-01-01T00:00:00Z",
    ...cost,
    ...overrides,
  };
}

function machine(id, slots, overrides = {}) {
  return {
    id,
    slots,
    cpu: slots,
    memoryGiB: slots * 2,
    diskGiB: slots * 3,
    tags: [],
    ...overrides,
  };
}

async function setup(t) {
  const dir = await main(["start"]);
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const input = join(dir, "input.json");
  function send(command, data) {
    writeFileSync(input, JSON.stringify(data));
    return main([command, dir, input]);
  }
  return {
    dir,
    status: () => main(["status", dir]),
    plan: (machines, candidates, maxStarts = 100) =>
      send("plan", { machines, candidates, maxStarts }),
    record: ({ key, version, taskId }, state, fields) =>
      send("record", { key, version, taskId, state, ...fields }),
  };
}

test("rank the entire AI Todo queue and ignore repeats and other states", async (t) => {
  const { plan } = await setup(t);
  const { launch } = await plan(
    [machine("a", 10)],
    [
      issue("low", 4),
      issue("none", 0),
      issue("later", 1),
      issue("older", 1, { createdAt: "2025-01-01T00:00:00Z" }),
      issue("taken", 1, { state: "Taken" }),
      issue("other", 1, { team: "ENG" }),
      issue("high", 2),
      issue("high", 2),
      issue("medium"),
    ],
  );
  assert.deepEqual(
    launch.map((job) => job.key),
    [
      "issue:older",
      "issue:later",
      "issue:high",
      "issue:medium",
      "issue:low",
      "issue:none",
    ],
  );
});

test("fit portable work around a heavy native job and keep filling other machines", async (t) => {
  const { plan } = await setup(t);
  const { launch, deferred } = await plan(
    [machine("a", 8, { tags: ["native"] }), machine("b", 3)],
    [
      issue("portable", 1),
      issue("build", 2, { tags: ["native"], memoryGiB: 16 }),
      issue("missing", 2, { tags: ["unavailable"] }),
      issue("next"),
      issue("last"),
    ],
  );
  assert.deepEqual(
    launch.map((job) => job.owner),
    ["b", "a", "b", "b"],
  );
  assert.deepEqual(deferred, ["issue:missing"]);
});

test("scale past two jobs and honor each resource budget and agent availability", async (t) => {
  const { plan } = await setup(t);
  const candidates = Array.from({ length: 20 }, (_, i) => issue(String(i)));
  const hosts = [
    machine("a", 12, { cpu: 4 }),
    machine("b", 12, { memoryGiB: 6 }),
    machine("c", 12, { diskGiB: 6 }),
    machine("d", 0),
  ];
  assert.equal((await plan(hosts, candidates, 5)).launch.length, 5);
  assert.equal((await plan(hosts, candidates)).launch.length, 4);
  assert.equal((await plan(hosts, candidates)).launch.length, 0);
});

test("reserve one main repair per cause independently of Linear", async (t) => {
  const { plan } = await setup(t);
  const ci = { kind: "ci", cause: "compiler", ...cost };
  const hosts = [machine("a", 1)];
  const { launch } = await plan(hosts, [issue("urgent", 1), ci, ci]);
  assert.deepEqual(
    launch.map((entry) => entry.key),
    ["ci:compiler"],
  );
  assert.equal((await plan([machine("b", 3)], [ci])).launch.length, 0);
});

test("waits keep disk only and repairs resume on the original thread ahead of new work", async (t) => {
  const { plan, record, status } = await setup(t);
  const hosts = [machine("a", 1, { diskGiB: 6 })];
  const [first] = (await plan(hosts, [issue("first")])).launch;
  const running = await record(first, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const waiting = await record(running, "waiting", {
    prs: [{ url: "pr", head: "revision" }],
    note: "CI pending",
  });
  assert.equal(
    (await plan([machine("a", 1)], [issue("second")])).launch.length,
    0,
  );
  const [second] = (await plan(hosts, [issue("second")])).launch;
  await record(waiting, "ready", { note: "CI failure" });
  assert.equal((await plan([machine("b", 3)], [])).launch.length, 0);
  await record(second, "released", { note: "Lost claim" });
  const [repair] = (await plan(hosts, [issue("urgent", 1)])).launch;
  assert.equal(repair.threadId, "thread");
  assert.equal(repair.diskGiB, 3);
  await assert.rejects(
    record(repair, "running", { threadId: "other", taskId: "next" }),
    /Wrong worker/,
  );
  await assert.rejects(
    record(repair, "running", { threadId: "thread", taskId: "task" }),
    /new task/,
  );
  const resumed = await record(repair, "running", {
    threadId: "thread",
    taskId: "next",
  });
  await assert.rejects(
    record(running, "done", { note: "Late result" }),
    /stale/,
  );
  await assert.rejects(
    record(resumed, "done", { taskId: running.taskId, note: "Old attempt" }),
    /Wrong task/,
  );
  await record(resumed, "done", { note: "Merged and verified" });
  assert.equal((await status())[first.key].state, "done");
  assert.equal(
    (await plan(hosts, [issue("first"), issue("second")])).launch.length,
    0,
  );
});

test("a lost launch response stays reserved until explicit reconciliation", async (t) => {
  const { plan, record, status } = await setup(t);
  const hosts = [machine("a", 2)];
  const candidates = [issue("one")];
  const [job] = (await plan(hosts, candidates)).launch;
  assert.deepEqual((await status())[job.key], job);
  assert.equal((await plan(hosts, candidates)).launch.length, 0);
  const blocked = await record(job, "blocked", { note: "Uncertain launch" });
  await assert.rejects(record(blocked, "ready", { note: "Wake" }), /No worker/);
  const released = await record(blocked, "released", {
    note: "No launch or claim",
  });
  await record(released, "retry", { note: "Access restored" });
  const [next] = (await plan(hosts, candidates)).launch;
  assert.ok(next.version > released.version);
});

test("malformed input and another writer leave the ledger untouched", async (t) => {
  const { plan, record, status, dir } = await setup(t);
  const host = machine("a", 1);
  await assert.rejects(plan([host, host], []), /Duplicate/);
  await assert.rejects(plan([host], [issue("bad", 1, { cpu: 0 })]), /budgets/);
  await assert.rejects(plan([host], [issue("bad", 9)]), /priority/);
  const [job] = (await plan([host], [issue("valid")])).launch;
  await assert.rejects(
    record(job, "done", { note: "premature" }),
    /transition/,
  );
  mkdirSync(join(dir, "writing"));
  await assert.rejects(plan([host], []), /EEXIST/);
  assert.deepEqual(await status(), { [job.key]: job });
});
