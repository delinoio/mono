// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import {
  availableMemoryBytes,
  effectiveIdleFraction,
  main,
  parseVmStat,
} from "./dispatch.mjs";

const cost = { tier: "standard", cpu: 1, memoryGiB: 2, diskGiB: 3, tags: [] };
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
    profiles: ["deepseek"],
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
    send,
    status: () => main(["status", dir]),
    stats: () => main(["stats", dir]),
    plan: (
      machines,
      candidates,
      maxStarts = 100,
      maxNewIssues,
      maxProviderStarts,
    ) =>
      send("plan", {
        machines,
        candidates,
        maxStarts,
        maxNewIssues,
        maxProviderStarts,
      }),
    record: ({ key, version, taskId }, state, fields) =>
      send("record", { key, version, taskId, state, ...fields }),
  };
}

test("rank the Todo queue for https://linear.app/delinoio/team/AI and ignore duplicates and other states", async (t) => {
  const { plan } = await setup(t);
  const { launch } = await plan(
    [machine("a", 10)],
    [
      issue("low", 4),
      issue("none", 0),
      issue("later", 1),
      issue("older", 1, { createdAt: "2025-01-01T00:00:00Z" }),
      issue("done", 1, { state: "Done" }),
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
  assert.equal(repair.profile, first.profile);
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
  await record(resumed, "done", {
    note: "Merged and verified",
    outcome: "merged",
  });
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

test("uncertain workers keep capacity until confirmed stopped", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 1, { diskGiB: 6 })];
  const [job] = (await plan(hosts, [issue("first")])).launch;
  const running = await record(job, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const blocked = await record(running, "blocked", { note: "Disconnected" });
  assert.equal((await plan(hosts, [issue("other")])).launch.length, 0);
  await assert.rejects(
    record(blocked, "transfer", { note: "Unreachable" }),
    /transition/,
  );
  await assert.rejects(
    record(blocked, "parked", { note: "Unreachable" }),
    /stopped/,
  );
  const parked = await record(blocked, "parked", {
    stopped: true,
    note: "Exit confirmed",
  });
  assert.equal(
    (await plan([machine("a", 1)], [issue("other")])).launch.length,
    0,
  );
  const [other] = (await plan(hosts, [issue("other")])).launch;
  assert.equal(other.key, "issue:other");
  const ready = await record(parked, "ready", { note: "Access restored" });
  const waiting = await record(ready, "waiting", {
    note: "Checks restarted",
    prs: [{ url: "pr", head: "sha" }],
  });
  const again = await record(waiting, "ready", { note: "Checks passed" });
  await record(again, "done", {
    note: "External merge verified",
    outcome: "merged",
  });
  assert.equal((await plan(hosts, [])).remaining, 0);
});

test("transfer preserves PRs but needs a fresh compatible checkout and worker", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 1, { tags: ["native"] })];
  const [job] = (await plan(hosts, [issue("first", 1, { tags: ["native"] })]))
    .launch;
  const ids = { taskId: "task", threadId: "thread" };
  const running = await record(job, "running", ids);
  const prs = [{ url: "pr", head: "sha" }];
  const parked = await record(running, "parked", {
    stopped: true,
    note: "Exit confirmed",
    prs,
  });
  const transfer = {
    note: "Verified remote branch",
    destination: "b",
    revision: "sha",
    recoverable: true,
  };
  await assert.rejects(
    record(parked, "transfer", { ...transfer, recoverable: false }),
    /checkpoint/,
  );
  await assert.rejects(
    record(parked, "transfer", { ...transfer, destination: "a" }),
    /destination/,
  );
  await record(parked, "transfer", transfer);
  for (const host of [
    machine("b", 1),
    machine("b", 1, { tags: ["native"], diskGiB: 2 }),
    machine("c", 1, { tags: ["native"] }),
  ])
    assert.equal((await plan([...hosts, host], [])).launch.length, 0);
  const [next] = (await plan([machine("b", 1, { tags: ["native"] })], []))
    .launch;
  assert.equal(next.owner, "b");
  assert.equal(next.threadId, undefined);
  assert.deepEqual(next.prs, prs);
  assert.equal(next.handoff.revision, "sha");
  await assert.rejects(record(next, "running", ids), /new worker/);
  await assert.rejects(
    record(running, "done", { note: "Late result" }),
    /stale/,
  );
  await record(next, "running", { taskId: "new", threadId: "another" });
});

test("only fresh, explicitly confirmed main CI recurrences reopen done jobs", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 2)];
  const candidates = [{ kind: "ci", cause: "compiler", ...cost }, issue("one")];
  const finish = async (job, id) => {
    const running = await record(job, "running", { taskId: id, threadId: id });
    return record(running, "done", { note: "Verified", outcome: "merged" });
  };
  const [ci, other] = (await plan(hosts, candidates)).launch;
  const fixed = await finish(ci, "first");
  const closed = await finish(other, "second");
  const evidence = {
    note: "Reproduced on main",
    runUrl: "run",
    revision: "new",
  };
  await assert.rejects(record(closed, "retry", evidence), /recurrence/);
  await assert.rejects(
    record(fixed, "retry", { note: "Old failure" }),
    /recurrence/,
  );
  await record(fixed, "retry", evidence);
  assert.equal((await plan(hosts, [])).launch.length, 0);
  const [repair] = (await plan(hosts, candidates)).launch;
  assert.equal(repair.threadId, undefined);
  assert.equal(repair.key, ci.key);
  assert.ok(repair.version > fixed.version);
  const done = await finish(repair, "third");
  await assert.rejects(record(done, "retry", evidence), /Already handled/);
});

test("merge-ready work leads repairs and a backlog limit only throttles new issues", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 6)];
  const prs = [{ url: "pr", head: "revision" }];
  const { launch } = await plan(hosts, [issue("a"), issue("b")]);
  for (const job of launch) {
    const running = await record(job, "running", {
      taskId: job.key,
      threadId: job.key,
    });
    const waiting = await record(running, "waiting", { note: "Checks", prs });
    const mergeReady = job.key === "issue:b";
    await assert.rejects(
      record(waiting, "ready", { note: "Stale", mergeReady: true }),
      /heads/,
    );
    await record(waiting, "ready", { note: "Rechecked", prs, mergeReady });
  }
  const candidates = [
    issue("urgent", 1),
    issue("lower"),
    { kind: "ci", cause: "build", ...cost },
  ];
  await assert.rejects(plan(hosts, candidates, 6, -1), /limit/);
  const first = await plan(hosts, candidates, 1, 0);
  assert.equal(first.launch[0].key, "issue:b");
  assert.equal(first.launch[0].mergeReady, undefined);
  const next = await plan(hosts, candidates, 6, 0);
  assert.deepEqual(
    next.launch.map((job) => job.key),
    ["issue:a", "ci:build"],
  );
  assert.equal(next.remaining, 2);
  const limited = await plan(hosts, candidates, 6, 1);
  assert.deepEqual(
    limited.launch.map((job) => job.key),
    ["issue:urgent"],
  );
  assert.equal(limited.remaining, 1);
});

test("stats separate merged throughput, waiting, releases and real retries", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000 });
  const { plan, record, stats, status } = await setup(t);
  const hosts = [machine("a", 2)];
  assert.equal((await stats()).mergedPerHour, null);
  const [job, other] = (await plan(hosts, [issue("one"), issue("two")])).launch;
  const running = await record(job, "running", {
    taskId: "first",
    threadId: "worker",
  });
  const released = await record(other, "released", { note: "Lost claim" });
  t.mock.timers.tick(600000);
  const wait = {
    note: "CI queued",
    bottleneck: "ci",
    prs: [{ url: "pr", head: "head" }],
    retries: 2,
  };
  await assert.rejects(
    record(running, "waiting", { ...wait, retries: -1 }),
    /retry count/,
  );
  const waiting = await record(running, "waiting", wait);
  await assert.rejects(record(running, "waiting", wait), /stale/);
  t.mock.timers.tick(2400000);
  await record(waiting, "ready", { note: "Passed" });
  const [resume] = (await plan(hosts, [])).launch;
  const resumed = await record(resume, "running", {
    taskId: "second",
    threadId: "worker",
  });
  t.mock.timers.tick(600000);
  await assert.rejects(record(resumed, "done", { note: "Unknown" }), /outcome/);
  await record(resumed, "done", { note: "Verified", outcome: "merged" });
  t.mock.timers.tick(600000);
  const snapshot = await status();
  const report = await stats();
  assert.deepEqual(await status(), snapshot);
  assert.equal(report.partial, false);
  assert.equal(report.mergedPerHour, 1);
  assert.equal(report.retries, 2);
  const [m] = report.machines;
  assert.equal(m.successRate, 0.5);
  assert.equal(m.runningMs, 1200000);
  assert.equal(m.elapsedMs, 3600000);
  assert.deepEqual(m.bottlenecks.ci, { count: 1, ms: 2400000 });
  await record(released, "retry", { note: "Access restored" });
  const [again] = (await plan([machine("b", 1)], [issue("two")])).launch;
  const checked = await record(again, "running", {
    taskId: "third",
    threadId: "other",
  });
  await record(checked, "done", {
    note: "Landed independently",
    outcome: "already-fixed",
  });
  const final = await stats();
  assert.equal(final.retries, 3);
  assert.equal(final.merged, 1);
  assert.equal(final.machines[1].successRate, 1);
  assert.equal(final.machines[1].retries, 1);
  assert.equal(final.machines[0].successRate, 0.5);
});

test("status ledgers from before metrics remain readable and flag missing history", async (t) => {
  const { dir, stats } = await setup(t);
  writeFileSync(
    join(dir, "jobs.json"),
    JSON.stringify({ "issue:old": { state: "done", version: 3 } }),
  );
  const report = await stats();
  assert.equal(report.partial, true);
  assert.equal(report.mergedPerHour, null);
});

test("balance providers across hosts and refills while honoring shared start limits", async (t) => {
  const { plan, record } = await setup(t);
  const profiles = ["sonnet", "terra", "carbon"];
  const hosts = [machine("a", 4, { profiles }), machine("b", 4, { profiles })];
  const complex = (id) => issue(id, 3, { tier: "complex" });
  const [first] = (await plan(hosts, [complex("a")])).launch;
  assert.equal(first.profile, "sonnet");
  const more = await plan(hosts, [complex("b"), complex("c"), complex("d")]);
  assert.deepEqual(
    more.launch.map((j) => j.profile),
    ["terra", "carbon", "sonnet"],
  );
  const limited = await plan(hosts, [complex("e"), complex("f")], 2, 2, {
    codex: 0,
    claude: 1,
    gemini: 0,
  });
  assert.deepEqual(
    limited.launch.map((j) => j.profile),
    ["sonnet"],
  );
  assert.deepEqual(limited.deferred, ["issue:f"]);
  await record(first, "released", { note: "No claim" });
  assert.equal((await plan(hosts, [complex("g")])).launch[0].profile, "terra");
});

test("standard work shares the OpenCode limit across hosts", async (t) => {
  const { plan } = await setup(t);
  const hosts = [machine("a", 1), machine("b", 1)];
  const { launch, deferred } = await plan(
    hosts,
    [{ kind: "ci", cause: "build", ...cost }, issue("a")],
    2,
    2,
    { opencode: 1, codex: 0 },
  );
  assert.deepEqual(launch.map((job) => job.profile), ["deepseek"]);
  assert.deepEqual(deferred, ["issue:a"]);
});

test("high risk prefers Astra even under load and never uses a weaker worker", async (t) => {
  const { plan } = await setup(t);
  const hosts = [
    machine("a", 4, { profiles: ["deepseek", "opus"] }),
    machine("b", 2, { profiles: ["astra"] }),
  ];
  const ci = { kind: "ci", cause: "protection", ...cost, tier: "high-risk" };
  const risky = (id) => issue(id, 1, { tier: "high-risk" });
  const { launch } = await plan(hosts, [risky("a"), risky("b"), ci]);
  assert.deepEqual(
    launch.map((j) => j.profile),
    ["astra", "astra", "opus"],
  );
  const ordinary = [machine("c", 2, { profiles: ["terra", "deepseek"] })];
  const result = await plan(ordinary, [
    risky("c"),
    issue("d", 2, { tier: "simple" }),
  ]);
  assert.deepEqual(result.deferred, ["issue:c"]);
  assert.equal(result.launch[0].profile, "deepseek");
});

test("a continuation stays pinned and a transfer uses the destination's eligible profiles", async (t) => {
  const { plan, record } = await setup(t);
  const host = (id, profile) => machine(id, 1, { profiles: [profile] });
  const [job] = (
    await plan([host("a", "astra")], [issue("a", 4, { tier: "high-risk" })])
  ).launch;
  const running = await record(job, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const waiting = await record(running, "waiting", {
    note: "CI",
    prs: [{ url: "pr", head: "sha" }],
  });
  const ready = await record(waiting, "ready", { note: "Reviews" });
  assert.deepEqual((await plan([host("a", "opus")], [])).launch, []);
  const parked = await record(ready, "parked", {
    note: "Exit confirmed",
    stopped: true,
  });
  await record(parked, "transfer", {
    note: "Verified",
    destination: "b",
    revision: "sha",
    recoverable: true,
  });
  assert.deepEqual((await plan([host("b", "deepseek")], [])).launch, []);
  const [replacement] = (await plan([host("b", "opus")], [])).launch;
  assert.equal(replacement.profile, "opus");
  assert.equal(replacement.tier, "high-risk");
});

test("reject invalid routing inputs before reserving work", async (t) => {
  const { plan, status } = await setup(t);
  await assert.rejects(
    plan([machine("a", 1)], [issue("a", 1, { tier: "other" })]),
    /tier/,
  );
  await assert.rejects(
    plan([machine("a", 1, { profiles: ["unknown"] })], []),
    /profile/,
  );
  await assert.rejects(plan([], [], 1, 1, { codex: -1 }), /provider/);
  assert.deepEqual(await status(), {});
});

test("a worker's higher risk assessment survives release and stale shortlist data", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 2, { profiles: ["deepseek", "astra"] })];
  const candidates = [issue("a", 1, { tier: "simple" })];
  const [first] = (await plan(hosts, candidates)).launch;
  const running = await record(first, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const released = await record(running, "released", {
    note: "Billing change, stopped before claim",
    tier: "high-risk",
  });
  await record(released, "retry", { note: "Qualified worker available" });
  const [next] = (await plan(hosts, candidates)).launch;
  assert.equal(next.tier, "high-risk");
  assert.equal(next.profile, "astra");
  assert.equal(next.threadId, undefined);
});

test("leave a limited provider start for a repair that requires it", async (t) => {
  const { plan } = await setup(t);
  const hosts = [machine("a", 2, { profiles: ["terra", "sonnet", "astra"] })];
  const { launch } = await plan(
    hosts,
    [
      issue("urgent", 1, { tier: "complex" }),
      issue("sensitive", 2, { tier: "high-risk" }),
    ],
    2,
    2,
    { codex: 1 },
  );
  assert.deepEqual(
    launch.map((j) => j.profile),
    ["sonnet", "astra"],
  );
});

test("only use the selected tier's models even when other providers are idle", async (t) => {
  const { plan } = await setup(t);
  const tiers = {
    simple: ["deepseek"],
    standard: ["deepseek"],
    advanced: ["deepseek", "sonnet"],
    complex: ["sonnet", "astra", "terra", "carbon"],
    exceptional: ["astra", "opus", "neon"],
    "high-risk": ["astra", "opus", "neon"],
  };
  const profiles = new Set([
    ...Object.values(tiers).flat(),
    "sol",
    "astra-xhigh",
    "opus-xhigh",
  ]);
  for (const [tier, allowed] of Object.entries(tiers)) {
    for (const profile of profiles) {
      const { launch } = await plan(
        [machine(profile, 10, { profiles: [profile] })],
        [issue(tier + "-" + profile, 1, { tier })],
      );
      assert.deepEqual(
        launch.map((j) => j.profile),
        allowed.includes(profile) ? [profile] : [],
        tier + " with " + profile,
      );
    }
  }
});

test("reported retries alone never upgrade the worker on a PR wake", async (t) => {
  const { plan, record } = await setup(t);
  const hosts = [machine("a", 1, { profiles: ["deepseek", "sol", "astra"] })];
  const [first] = (await plan(hosts, [issue("one")])).launch;
  const running = await record(first, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const waiting = await record(running, "waiting", {
    retries: 3,
    note: "Checks rerun",
    prs: [{ url: "pr", head: "sha" }],
  });
  await record(waiting, "ready", { note: "CI failure" });
  const [resume] = (await plan(hosts, [])).launch;
  assert.equal(resume.threadId, "thread");
  assert.equal(resume.tier, "standard");
  assert.equal(resume.profile, "deepseek");
});

test("reject disabled profiles and never resume unverified models", async (t) => {
  const { dir, plan } = await setup(t);
  const jobs = {};
  for (const profile of ["luna", "haiku", "helium", "hydrogen", undefined]) {
    if (profile) {
      await assert.rejects(
        plan([machine("a", 1, { profiles: ["deepseek", profile] })], []),
        /Invalid machine model profiles/,
      );
    }
    const key = `issue:${profile ?? "missing"}`;
    jobs[key] = {
      ...cost,
      key,
      owner: "a",
      state: "ready",
      version: 4,
      profile,
      threadId: key,
    };
  }
  writeFileSync(join(dir, "jobs.json"), JSON.stringify(jobs));
  const { launch, deferred } = await plan([machine("a", 6)], [issue("new")]);
  assert.deepEqual(launch.map((job) => job.key), ["issue:new"]);
  assert.deepEqual(deferred.sort(), Object.keys(jobs).sort());
});

test("existing legacy Sol and XHigh threads can resume without offering them for new work", async (t) => {
  for (const profile of ["sol", "astra-xhigh"]) {
    const { dir, plan } = await setup(t);
    const job = {
      ...cost,
      key: "issue:old",
      owner: "a",
      state: "ready",
      version: 4,
      tier: "high-risk",
      profile,
      threadId: "original",
      taskId: "previous",
    };
    writeFileSync(join(dir, "jobs.json"), JSON.stringify({ [job.key]: job }));
    const { launch, deferred } = await plan(
      [machine("a", 2, { profiles: [profile] })],
      [issue("new", 1, { tier: "high-risk" })],
    );
    assert.equal(launch.length, 1);
    assert.equal(launch[0].threadId, "original");
    assert.equal(launch[0].profile, job.profile);
    assert.deepEqual(deferred, ["issue:new"]);
  }
});

const receipt = {
  taskId: "task",
  status: "completed",
  workState: "result_available",
  hasPendingChildRuns: false,
  hasPendingQuestion: false,
  pendingApproval: null,
  summary: "Already delivered in the notification",
};

test("compact commands reserve, acknowledge, finish and resume without echoing results", async (t) => {
  const { dir, send, status } = await setup(t);
  const snapshot = {
    machines: [machine("a", 1)],
    candidates: [issue("one"), issue("two")],
    maxStarts: 1,
  };
  const [launch] = (await send("next", snapshot)).launch;
  assert.equal(launch.timeline, undefined);
  assert.equal((await send("next", snapshot)).launch.length, 0);
  const key = launch.key;
  const ack = {
    key,
    version: 1,
    result: { taskId: "task", childThreadId: "thread" },
  };
  const running = await send("ack", ack);
  assert.deepEqual(running, { key, version: 2, state: "running" });
  await assert.rejects(send("ack", ack), /stale/);
  const prs = [{ url: "pr", head: "sha" }];
  const event = {
    ...running,
    result: receipt,
    state: "waiting",
    prs,
    note: "queue",
    bottleneck: "ci",
    retries: 2,
  };
  const waiting = await send("complete", event);
  await assert.rejects(send("complete", event), /stale/);
  const dashboard = await main(["dashboard", dir]);
  assert.equal(dashboard.states.waiting, 1);
  assert.equal(dashboard.machines[0].bottlenecks.ci.count, 1);
  assert.deepEqual(dashboard.machines[0].reserved, {
    slots: 0,
    cpu: 0,
    memoryGiB: 0,
    diskGiB: 3,
  });
  assert.equal(dashboard.retries, 2);
  assert.ok(!JSON.stringify(await status()).includes(receipt.summary));
  const ready = await send("wake", { ...waiting, note: "CI failed", prs });
  assert.equal(ready.state, "ready");
  const [resume] = (await send("next", snapshot)).launch;
  assert.equal(resume.threadId, "thread");
  assert.equal(resume.taskId, undefined);
  assert.equal(resume.key, key);
  const result = { taskId: "resumed", threadId: "thread" };
  const second = await send("ack", { key, version: resume.version, result });
  const done = {
    ...second,
    state: "done",
    note: "Verified merge",
    outcome: "merged",
  };
  await assert.rejects(
    send("complete", { ...done, result: receipt }),
    /Wrong task/,
  );
  await send("complete", { ...done, result: { ...receipt, ...result } });
  assert.equal((await main(["dashboard", dir])).merged, 1);
});

test("check remote acknowledgements and require terminal evidence before releasing capacity", async (t) => {
  const { plan, send, status, dir } = await setup(t);
  const [job] = (await plan([machine("mac", 1)], [issue("one")])).launch;
  const { key, version } = job;
  const remoteChild = { environmentId: "mac", threadId: "remote" };
  const result = { taskId: "task", childThreadId: null, remoteChild };
  await assert.rejects(
    send("ack", {
      key,
      version,
      result: {
        ...result,
        remoteChild: { ...remoteChild, environmentId: "win" },
      },
    }),
    /environment/,
  );
  const running = await send("ack", { key, version, result });
  assert.equal((await status())[key].threadId, "remote");
  const event = {
    ...running,
    state: "done",
    note: "verified",
    outcome: "already-fixed",
  };
  for (const change of [
    { status: "failed" },
    { workState: "waiting_for_children" },
    { hasPendingChildRuns: true },
    { hasPendingChildRuns: undefined },
    { hasPendingQuestion: true },
    { pendingApproval: {} },
    { childThreadId: "another" },
  ])
    await assert.rejects(
      send("complete", { ...event, result: { ...receipt, ...change } }),
    );
  assert.equal((await status())[key].version, running.version);
  assert.equal((await main(["dashboard", dir])).machines[0].reserved.slots, 1);
});

test("a launch response cannot acknowledge two assignments", async (t) => {
  const { plan, send, status } = await setup(t);
  const {
    launch: [first, second],
  } = await plan([machine("a", 2)], [issue("one"), issue("two")]);
  const result = { taskId: "task", childThreadId: "thread" };
  await send("ack", { key: first.key, version: first.version, result });
  await assert.rejects(
    send("ack", { key: second.key, version: second.version, result }),
    /already assigned/,
  );
  assert.deepEqual((await status())[second.key], second);
});

async function waitingForReviews(t) {
  const run = await setup(t);
  const [job] = (await run.plan([machine("a", 1)], [issue("one")])).launch;
  const running = await run.record(job, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const prs = [
    { url: "first", head: "sha" },
    { url: "second", head: "other" },
  ];
  const waiting = await run.record(running, "waiting", {
    prs,
    note: "CI pending",
    bottleneck: "ci",
  });
  const lookup = (url) => main(["pr", run.dir, url]);
  return { ...run, lookup, prs, waiting };
}

test("PR observations return only changes and preserve unrelated PRs and wait metrics", async (t) => {
  const { send, lookup, waiting, prs, stats, status } =
    await waitingForReviews(t);
  const { key, version } = waiting;
  const observation = {
    key,
    version,
    ...prs[0],
    ci: "pending",
    codex: "passed",
    independent: "passed",
    unresolved: ["y", "x"],
    mergeability: "clean",
    state: "open",
  };
  const first = await send("observe", observation);
  assert.ok(first.changed.includes("ci"));
  const repeat = await send("observe", {
    ...observation,
    version: first.version,
    unresolved: ["x", "y"],
  });
  assert.deepEqual(repeat.changed, []);
  assert.equal(repeat.version, first.version);
  const update = await send("observe", {
    key,
    version: first.version,
    ...prs[0],
    ci: "passed",
  });
  assert.deepEqual(update.changed, ["ci"]);
  assert.equal((await lookup("first")).codex, "passed");
  assert.equal((await lookup("first")).ci, "passed");
  assert.equal((await lookup("second")).ci, undefined);
  assert.equal((await stats()).machines[0].bottlenecks.ci.count, 1);
  assert.deepEqual((await status())[key].timeline, waiting.timeline);
  await assert.rejects(send("observe", observation), /stale/);
  await assert.rejects(lookup("unrelated"), /Unknown/);
  await assert.rejects(
    send("observe", {
      key,
      version: update.version,
      url: "unrelated",
      head: "new",
      ci: "passed",
    }),
    /Unknown/,
  );
  await assert.rejects(
    send("observe", {
      key,
      version: update.version,
      ...prs[0],
      independent: "approved-maybe",
    }),
    /independent/,
  );
});

test("pending CodSpeed analysis counts as CI and a push clears its result", async (t) => {
  const { send, waiting, prs, lookup } = await waitingForReviews(t);
  const { key, version } = waiting;
  const observed = await send("observe", {
    key,
    version,
    ...prs[0],
    ci: "passed",
    codspeed: "pending",
  });
  assert.equal((await lookup("first")).codspeed, "pending");
  await send("observe", {
    key,
    version: observed.version,
    ...prs[1],
    ci: "passed",
  });
  const report = await send("report", { machines: [machine("a", 4)] });
  assert.equal(report.waits.ci, 1);
  const pr = await lookup("first");
  await send("observe", { key, version: pr.version, url: pr.url, head: "new" });
  assert.equal((await lookup("first")).codspeed, undefined);
});

test("a push discards review evidence and merge priority, including for a stacked wake", async (t) => {
  const { send, lookup, waiting, prs, status } = await waitingForReviews(t);
  const { key, version } = waiting;
  const observed = await send("observe", {
    key,
    version,
    ...prs[0],
    ci: "passed",
    codex: "passed",
    independent: "passed",
    unresolved: [],
  });
  const wake = {
    key,
    version: observed.version,
    prs,
    note: "Verified both heads",
    mergeReady: true,
  };
  await assert.rejects(send("wake", { ...wake, prs: [prs[0]] }), /heads/);
  await assert.rejects(
    send("wake", { ...wake, prs: [prs[0], prs[0]] }),
    /heads/,
  );
  const ready = await send("wake", wake);
  assert.equal((await lookup("first")).independent, "passed");
  assert.equal((await status())[key].mergeReady, true);
  const changed = await send("observe", {
    key,
    version: ready.version,
    url: "first",
    head: "new",
    ci: "pending",
  });
  assert.ok(changed.changed.includes("head"));
  const pr = await lookup("first");
  assert.equal(pr.head, "new");
  assert.equal(pr.codex, undefined);
  assert.equal(pr.independent, undefined);
  assert.equal(pr.unresolved, undefined);
  assert.equal((await status())[key].mergeReady, undefined);
  assert.equal((await lookup("second")).head, "other");
});

test("observations cannot alter a live assignment or acknowledge a stale wake", async (t) => {
  const { send, lookup, waiting, prs, plan, status } =
    await waitingForReviews(t);
  const { key, version } = waiting;
  const push = await send("observe", {
    key,
    version,
    url: "second",
    head: "new",
  });
  await assert.rejects(
    send("wake", { key, version: push.version, prs, note: "late event" }),
    /heads/,
  );
  await send("wake", {
    key,
    version: push.version,
    prs: [prs[0], { url: "second", head: "new" }],
    note: "repair",
  });
  const [launch] = (await plan([machine("a", 1)], [])).launch;
  await assert.rejects(
    send("observe", {
      key,
      version: launch.version,
      ...prs[0],
      state: "merged",
    }),
    /waiting or ready/,
  );
  assert.equal((await lookup("first")).version, launch.version);
  assert.equal((await status())[key].state, "launching");
});

test("hold removes a ready PR from dispatch and survives stale events and restart", async (t) => {
  const { send, dir, waiting, lookup, prs, plan, record, status } =
    await waitingForReviews(t);
  const { key, version } = waiting;
  const ready = await send("wake", {
    key,
    version,
    prs,
    note: "CI passed",
    mergeReady: true,
  });
  const input = {
    key,
    version: ready.version,
    ...prs[0],
    reason: "design pending",
    until: "operator decides",
  };
  await assert.rejects(send("hold", { ...input, until: "" }), /reason/);
  await assert.rejects(send("hold", { ...input, head: "old" }), /head/);
  const held = await send("hold", input);
  assert.equal((await lookup("first")).hold.until, input.until);
  assert.equal((await status())[key].mergeReady, undefined);
  await assert.rejects(send("hold", input), /stale/);
  await assert.rejects(
    send("observe", { ...held, ...prs[0], ci: "passed" }),
    /held/,
  );
  await assert.rejects(
    send("wake", { ...held, prs, note: "late notification" }),
    /held/,
  );
  await assert.rejects(
    record((await status())[key], "done", { outcome: "merged", note: "early" }),
    /held/,
  );
  const [other] = (await plan([machine("a", 2)], [issue("new")])).launch;
  assert.equal(other.key, "issue:new");
  const report = await main(["dashboard", dir]);
  assert.equal(report.held.length, 1);
  assert.equal(report.held[0].url, "first");
  assert.equal(report.machines[0].reserved.diskGiB, 6);
  const resumed = await send("resume", {
    key,
    version: held.version,
    url: "first",
    head: "new",
    note: "approved",
  });
  assert.equal((await lookup("first")).hold, undefined);
  assert.equal((await lookup("first")).head, "new");
  assert.equal((await lookup("first")).ci, undefined);
  assert.equal(resumed.state, "waiting");
  assert.deepEqual((await plan([machine("a", 3)], [])).launch, []);
  await send("wake", {
    ...resumed,
    prs: [{ url: "first", head: "new" }, prs[1]],
    note: "Rechecked",
  });
  assert.equal((await plan([machine("a", 3)], [])).launch[0].key, key);
});

test("only verified independent siblings can run alongside a held PR", async (t) => {
  const { send, waiting, prs, lookup, status, record } =
    await waitingForReviews(t);
  const held = await send("hold", {
    ...waiting,
    ...prs[0],
    reason: "hold",
    until: "approval",
  });
  const wake = { ...held, prs: [prs[1]], note: "repair" };
  await assert.rejects(send("wake", wake), /independent/);
  await send("wake", { ...wake, independent: true });
  const [job] = (
    await send("next", {
      machines: [machine("a", 1)],
      maxStarts: 1,
      candidates: [],
    })
  ).launch;
  assert.deepEqual(job.prs, [prs[1]]);
  const running = await record((await status())[job.key], "running", {
    taskId: "new",
    threadId: "thread",
  });
  await assert.rejects(
    send("resume", { ...running, ...prs[0], note: "go" }),
    /stopped/,
  );
  await record(running, "waiting", {
    prs: [{ url: "second", head: "fixed" }],
    note: "CI",
  });
  assert.equal((await lookup("first")).hold.reason, "hold");
  assert.equal((await lookup("second")).head, "fixed");
});

test("a fully held assignment cannot wake or transfer and reserves disk only", async (t) => {
  const { send, waiting, prs, dir, status, record } =
    await waitingForReviews(t);
  let last = waiting;
  for (const pr of prs)
    last = await send("hold", {
      ...last,
      ...pr,
      reason: "pause",
      until: "approval",
    });
  await assert.rejects(
    send("wake", { ...last, prs: [], independent: true, note: "wake" }),
    /held/,
  );
  const job = (await status())[waiting.key];
  await assert.rejects(record(job, "released", { note: "abandon" }), /held/);
  const report = await main(["dashboard", dir]);
  assert.equal(report.held.length, 2);
  assert.equal(report.machines[0].reserved.slots, 0);
  assert.equal(report.machines[0].reserved.diskGiB, 3);
  assert.equal(report.states.held, 1);
});

function sample(at, fields = {}) {
  return {
    at,
    cpu: 8,
    idleFraction: 0.75,
    freeGiB: 16,
    diskGiB: 40,
    ...fields,
  };
}

test("sustained measurements expand placement, new probes reduce it, and a reused sample cannot refill twice", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { send, status } = await setup(t);
  const host = machine("a", 8, { samples: [sample(999000)] });
  const snapshot = {
    machines: [host],
    maxStarts: 8,
    candidates: Array.from({ length: 8 }, (_, i) => issue(String(i))),
  };
  assert.equal((await send("next", snapshot)).launch.length, 1);
  assert.equal((await send("next", snapshot)).launch.length, 0);
  host.samples.push(sample(999500, { freeGiB: 8 }));
  assert.equal((await send("next", snapshot)).launch.length, 3);
  assert.equal((await send("next", snapshot)).launch.length, 0);
  host.samples = [sample(999500), sample(999900, { idleFraction: 0 })];
  assert.equal((await send("next", snapshot)).launch.length, 0);
  assert.equal(Object.keys(await status()).length, 4);
});

test("sample rotates one machine's readings and returns its capacity and intake", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { dir, send, status } = await setup(t);
  const file = join(dir, "snapshot.json");
  const reading = join(dir, "reading.json");
  const other = machine("b", 2, { samples: [sample(1)] });
  const snapshot = {
    maxStarts: 3,
    candidates: [issue("one")],
    machines: [machine("a", 8, { samples: [sample(998000)] }), other],
  };
  writeFileSync(file, JSON.stringify(snapshot));
  const load = () => JSON.parse(readFileSync(file, "utf8"));
  const refresh = (data, id = "a") => {
    writeFileSync(reading, JSON.stringify(data));
    return main(["sample", dir, file, id, reading]);
  };

  const joined = await refresh(sample(999000, { freeGiB: 8 }));
  assert.deepEqual(
    load().machines[0].samples.map(({ at }) => at),
    [998000, 999000],
  );
  assert.deepEqual(load().machines[1], other);
  assert.deepEqual(load().candidates, snapshot.candidates);
  assert.deepEqual(joined.machine, (await send("capacity", load()))[0]);
  assert.deepEqual(joined.intake, await send("intake", load()));
  assert.equal(joined.machine.available.memoryGiB, 8);

  await refresh([sample(999500), sample(999900)]);
  assert.deepEqual(
    load().machines[0].samples.map(({ at }) => at),
    [999500, 999900],
  );

  const before = readFileSync(file, "utf8");
  await assert.rejects(refresh(sample(999900)), /newer machine probe/);
  await assert.rejects(refresh(sample(999800)), /newer machine probe/);
  await assert.rejects(
    refresh([sample(999000), sample(999100)]),
    /newer machine probe/,
  );
  await assert.rejects(refresh(sample(1000001)), /Invalid machine probe/);
  await assert.rejects(refresh([]), /one or two/);
  await assert.rejects(refresh(sample(999950), "c"), /Unknown machine/);
  assert.equal(readFileSync(file, "utf8"), before);
  assert.deepEqual(await status(), {});
});

test("next reports remaining free launch slots after reservations", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { send } = await setup(t);
  const host = machine("a", 4, {
    samples: [sample(999000), sample(999500)],
  });
  const snapshot = {
    machines: [host],
    maxStarts: 4,
    candidates: [issue("one"), issue("two")],
  };
  const planned = await send("next", snapshot);
  assert.equal(planned.launch.length, 2);
  assert.equal(planned.freeSlots, 2);
  assert.deepEqual(planned.needsSample, []);
  const intake = await send("intake", snapshot);
  assert.equal(intake.free, 2);
  assert.equal(intake.pressure, 0);
});

test("refill a drained shortlist on the same wake as a repair, even with stale Todo rows", async (t) => {
  const { send, record, status } = await setup(t);
  const snapshot = {
    machines: [machine("a", 6)],
    maxStarts: 4,
    maxNewIssues: 3,
    candidates: [issue("done"), issue("repair")],
  };
  const [done, repair] = (await send("next", snapshot)).launch;
  const run = (job) =>
    record(job, "running", { taskId: job.key, threadId: job.key });
  await record(await run(done), "done", {
    note: "Verified",
    outcome: "merged",
  });
  const prs = [{ url: "pr", head: "sha" }];
  const waiting = await record(await run(repair), "waiting", {
    note: "CI",
    prs,
  });
  const [, planned] = await send("batch", [
    {
      op: "wake",
      key: waiting.key,
      version: waiting.version,
      note: "Fix CI",
      prs,
    },
    { op: "next", snapshot },
  ]);
  assert.equal(planned.launch.length, 1);
  assert.equal(planned.launch[0].threadId, repair.key);
  assert.equal(planned.remaining, 0);
  assert.equal(planned.freeSlots, 5);
  assert.deepEqual(planned.refill, { newIssues: 3, limit: 6 });

  snapshot.maxStarts -= planned.launch.length;
  snapshot.candidates.push(issue("a"), issue("b"), issue("c"));
  const filled = await send("next", snapshot);
  assert.equal(filled.launch.length, 3);
  assert.equal(filled.refill, null);
  assert.equal((await status())[done.key].state, "done");
});

test("refill notices survive redirected JSON and stop once a batch fills the pool", async (t) => {
  const { dir, send } = await setup(t);
  const snapshot = {
    machines: [machine("a", 12)],
    maxStarts: 12,
    candidates: [],
  };
  function cli(command, input) {
    const result = spawnSync(
      process.execPath,
      [join(import.meta.dirname, "dispatch.mjs"), command, dir, "-"],
      { input: JSON.stringify(input), encoding: "utf8" },
    );
    assert.equal(result.status, 0, result.stderr);
    return { data: JSON.parse(result.stdout), notice: result.stderr };
  }
  const empty = cli("next", snapshot);
  assert.deepEqual(empty.data.refill, { newIssues: 12, limit: 20 });
  assert.match(empty.notice, /refill.*20/i);
  snapshot.machines = [machine("a", 1, { diskGiB: 6 })];
  snapshot.candidates = [issue("a")];
  const [job] = (await send("next", snapshot)).launch;
  const running = await send("ack", {
    ...job,
    result: { taskId: "task", childThreadId: "thread" },
  });
  const complete = {
    ...running,
    state: "waiting",
    result: receipt,
    note: "CI",
    prs: [{ url: "pr", head: "sha" }],
  };
  const released = cli("complete", complete);
  assert.match(released.notice, /next/);
  const filled = cli("batch", [
    { op: "next", snapshot },
    { op: "next", snapshot: { ...snapshot, candidates: [issue("b")] } },
  ]);
  assert.equal(filled.data[1].launch.length, 1);
  assert.equal(filled.notice, "");

  await main(["stop", dir]);
  const late = cli("record", {
    ...released.data,
    taskId: "task",
    state: "done",
    note: "Verified merge after stop",
    outcome: "merged",
  });
  assert.equal(late.notice, "");
});

test("refill respects remaining intake, provider starts and usable resources", async (t) => {
  const { plan, send } = await setup(t);
  const hosts = [machine("a", 8), machine("b", 8)];
  const first = await plan(hosts, [issue("one")], 8, 2);
  assert.deepEqual(first.refill, { newIssues: 1, limit: 2 });
  const deferred = await plan(
    hosts,
    [issue("native", 1, { tags: ["other"] })],
    8,
    8,
    { opencode: 2 },
  );
  assert.equal(deferred.remaining, 1);
  assert.deepEqual(deferred.refill, { newIssues: 2, limit: 4 });
  const capped = await plan(hosts, [issue("two")], 8, 8, { opencode: 1 });
  assert.equal(capped.refill, null);
  assert.equal((await plan([machine("c", 4, { cpu: 0 })], [])).refill, null);
  await send("limits", { maxActiveIssues: 2 });
  assert.equal((await plan(hosts, [])).refill, null);
});

test("stale probes expose zero slots and request a fresh sample", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { dir, send } = await setup(t);
  const file = join(dir, "snapshot.json");
  const reading = join(dir, "reading.json");
  const host = machine("a", 2, { samples: [sample(1), sample(2)] });
  const unknownCpu = machine("b", 2, {
    samples: [sample(999000, { idleFraction: null })],
  });
  const offline = machine("c", 2, {
    idleReason: "offline",
    samples: [sample(1)],
  });
  const snapshot = {
    machines: [host, unknownCpu, offline],
    maxStarts: 4,
    candidates: [issue("one")],
  };
  writeFileSync(file, JSON.stringify(snapshot));
  const stale = await send("next", snapshot);
  assert.equal(stale.launch.length, 0);
  assert.equal(stale.freeSlots, 0);
  assert.equal(stale.refill, null);
  assert.deepEqual(stale.needsSample, ["a", "b"]);
  const blocked = await send("intake", snapshot);
  assert.equal(blocked.free, 0);
  assert.equal(blocked.newIssues, 0);
  assert.deepEqual(blocked.needsSample, ["a", "b"]);
  writeFileSync(reading, JSON.stringify([sample(999500), sample(999900)]));
  const sampledA = await main(["sample", dir, file, "a", reading]);
  assert.deepEqual(sampledA.intake.needsSample, ["b"]);
  const refreshedA = await send("next", JSON.parse(readFileSync(file, "utf8")));
  assert.equal(refreshedA.launch.length, 1);
  assert.equal(refreshedA.freeSlots, 1);
  assert.deepEqual(refreshedA.needsSample, ["b"]);
  await main(["sample", dir, file, "b", reading]);
  const refreshedAll = await send(
    "next",
    JSON.parse(readFileSync(file, "utf8")),
  );
  assert.deepEqual(refreshedAll.needsSample, []);
});

test("stale probe notices appear on stderr even when freeSlots is zero and refill is null", async (t) => {
  const { dir } = await setup(t);
  function cli(command, input) {
    const result = spawnSync(
      process.execPath,
      [join(import.meta.dirname, "dispatch.mjs"), command, dir, "-"],
      { input: JSON.stringify(input), encoding: "utf8" },
    );
    assert.equal(result.status, 0, result.stderr);
    return { data: JSON.parse(result.stdout), notice: result.stderr };
  }
  const now = Date.now();
  const fresh = [sample(now - 2000), sample(now - 1000)];
  const stale = [sample(1), sample(2)];
  const local = machine("local", 1, { samples: fresh });
  const remote = machine("m1-16", 2, { samples: stale });
  const offline = machine("win", 2, { idleReason: "offline", samples: stale });

  // Local takes the one issue, leaving freeSlots = 0 and refill = null,
  // while m1-16 is stale and win is explicitly offline.
  const fullWithStale = cli("next", {
    machines: [local, remote, offline],
    maxStarts: 3,
    candidates: [issue("one")],
  });
  assert.equal(fullWithStale.data.launch.length, 1);
  assert.equal(fullWithStale.data.freeSlots, 0);
  assert.equal(fullWithStale.data.refill, null);
  assert.deepEqual(fullWithStale.data.needsSample, ["m1-16"]);
  assert.match(fullWithStale.notice, /Refresh stale machine probes \(m1-16\)/);
  assert.doesNotMatch(fullWithStale.notice, /win/);

  // When both stale probes and refill capacity exist, stderr reminds of both.
  const withRefill = cli("next", {
    machines: [machine("local", 3, { samples: fresh }), remote],
    maxStarts: 3,
    candidates: [],
  });
  assert.ok(withRefill.data.refill);
  assert.match(
    withRefill.notice,
    /Refresh stale machine probes \(m1-16\) and refill/,
  );

  // Once the stale machine is refreshed, stderr clears.
  const cleared = cli("next", {
    machines: [
      machine("local", 1, { samples: fresh }),
      machine("m1-16", 2, { samples: fresh }),
    ],
    maxStarts: 2,
    candidates: [issue("two"), issue("three")],
  });
  assert.deepEqual(cleared.data.needsSample, []);
  assert.equal(cleared.notice, "");

  // Stopping the run fences next rather than emitting stale-probe reminders.
  await main(["stop", dir]);
  const stopped = spawnSync(
    process.execPath,
    [join(import.meta.dirname, "dispatch.mjs"), "next", dir, "-"],
    {
      input: JSON.stringify({
        machines: [remote],
        maxStarts: 1,
        candidates: [],
      }),
      encoding: "utf8",
    },
  );
  assert.equal(stopped.status, 1);
  assert.match(stopped.stderr, /Run stopped/);
  assert.doesNotMatch(stopped.stderr, /Refresh stale machine probes/);
});

test("sample measures the local machine twice when no reading is supplied", async (t) => {
  const { dir } = await setup(t);
  const file = join(dir, "snapshot.json");
  writeFileSync(
    file,
    JSON.stringify({ maxStarts: 1, machines: [machine("a", 1)] }),
  );
  const { machine: host, intake } = await main(["sample", dir, file, "a"]);
  const [first, second] = JSON.parse(readFileSync(file, "utf8")).machines[0]
    .samples;
  assert.ok(first.at < second.at);
  assert.equal(host.load.at, second.at);
  assert.equal(intake.free, host.available.slots);
});

test("review reservations, resource ceilings and idle reasons cover all eligible machines", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { send } = await setup(t);
  const samples = [sample(999000), sample(999500)];
  const host = machine("a", 4, {
    samples,
    reviews: [{ cpu: 2, memoryGiB: 2, diskGiB: 3 }],
  });
  const machines = [
    host,
    machine("b", 2, { samples: [sample(1)] }),
    machine("c", 2, { idleReason: "Missing toolchain" }),
    machine("d", 3, {
      samples: [sample(999000), sample(999500, { diskGiB: 1 })],
    }),
  ];
  const snapshot = {
    machines,
    maxStarts: 10,
    candidates: [issue("one"), issue("two"), issue("three")],
  };
  const before = await send("capacity", snapshot);
  assert.equal(before[0].reviews, 1);
  assert.equal(before[0].available.cpu, 2);
  assert.equal(before[1].idleReason, "stale probe");
  assert.equal(before[2].idleReason, "Missing toolchain");
  const { launch, idle } = await send("next", snapshot);
  assert.deepEqual(
    launch.map((job) => job.owner),
    ["a", "a"],
  );
  assert.equal(idle.find((row) => row.id === "d").reason, "diskGiB");
  const after = await send("capacity", snapshot);
  assert.equal(after[0].implementations, 2);
  assert.equal(after[0].available.cpu, 0);
  machines.push(machine("new", 2, { samples }));
  assert.equal((await send("next", snapshot)).launch[0].owner, "new");
});

test("measured free capacity accounts for running work once and guards invalid samples", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1000000 });
  const { send, plan, record } = await setup(t);
  const host = machine("a", 4);
  const [job] = (await plan([host], [issue("a")])).launch;
  await record(job, "running", { taskId: "task", threadId: "thread" });
  t.mock.timers.tick(10000);
  host.samples = [
    sample(1001000, { freeGiB: 2 }),
    sample(1002000, { freeGiB: 2 }),
  ];
  const snapshot = {
    machines: [host],
    maxStarts: 3,
    candidates: [issue("b"), issue("c")],
  };
  assert.equal((await send("next", snapshot)).launch.length, 1);
  for (const samples of [
    [sample(1002000, { freeGiB: -1 })],
    [sample(1002000, { idleFraction: 1.1 })],
    [sample(1002000, { load1: -1 })],
    [sample(1002000), sample(1002000)],
  ]) {
    await assert.rejects(plan([{ ...host, samples }], []), /probe/);
  }
  await assert.rejects(
    plan([{ ...host, reviews: [{ cpu: -1 }] }], []),
    /budgets/,
  );
});

test("progress reports show measured throughput, separate reviews and suppress unchanged updates", async (t) => {
  const now = 9000000;
  t.mock.timers.enable({ apis: ["Date"], now });
  const { send, plan, record, dir, status } = await setup(t);
  const host = machine("a", 4, {
    samples: [sample(now - 600), sample(now - 10)],
    reviews: [{ cpu: 1, memoryGiB: 1, diskGiB: 1 }],
  });
  const snapshot = { machines: [host] };
  const [launch] = (await plan([host], [issue("one")])).launch;
  const running = await record(launch, "running", {
    taskId: "task",
    threadId: "thread",
  });
  const start = await send("report", snapshot);
  assert.equal(
    start.freeSlots,
    (await send("capacity", snapshot)).reduce(
      (n, m) => n + m.available.slots,
      0,
    ),
  );
  assert.equal(start.machines[0].implementations, 1);
  assert.equal(start.machines[0].reviews, 1);
  assert.equal(start.machines[0].load.idleFraction, 0.75);
  t.mock.timers.tick(1000);
  host.samples = [
    host.samples.at(-1),
    sample(now + 500, { idleFraction: 0.74 }),
  ];
  assert.deepEqual(await send("report", snapshot), { changed: false });
  const prs = [
    { url: "first", head: "sha", openedAt: now - 60000, mergedAt: now - 1000 },
    {
      url: "second",
      head: "other",
      openedAt: now - 4800000,
      mergedAt: now - 4200000,
    },
  ];
  await assert.rejects(
    record(running, "done", {
      note: "delivered",
      outcome: "merged",
      prs: [{ ...prs[0], mergedAt: now - 70000 }],
    }),
    /time/,
  );
  await record(running, "done", { note: "delivered", outcome: "merged", prs });
  const before = await status();
  const report = await send("report", snapshot);
  assert.equal(report.merged, 1);
  assert.equal(report.mergedLastHour, 1);
  assert.deepEqual(report.pullRequests, {
    merged: 2,
    lastHour: 1,
    timed: 2,
    averageMs: 329500,
    missingMergeTime: 0,
  });
  assert.deepEqual(await send("report", snapshot), { changed: false });
  assert.deepEqual(await status(), before);
  t.mock.timers.tick(3600001);
  const later = await send("report", snapshot);
  assert.equal(later.mergedLastHour, 0);
  assert.equal(later.pullRequests.lastHour, 0);
  assert.equal(later.machines[0].idleReason, "stale probe");
  assert.equal((await main(["dashboard", dir])).pullRequests.merged, 2);
});

test("report current blockers separately from historical waits and held PRs", async (t) => {
  const { send, waiting, prs, plan, record, dir } = await waitingForReviews(t);
  const host = machine("a", 4);
  const [extra] = (await plan([host], [issue("two")])).launch;
  const blocked = await record(extra, "blocked", {
    note: "access expired",
    bottleneck: "permissions",
  });
  const snapshot = { machines: [host] };
  const pending = await send("report", snapshot);
  assert.equal(pending.waits.ci, 1);
  assert.equal(pending.waits.permissions, 1);
  await send("observe", {
    key: waiting.key,
    version: waiting.version,
    ...prs[1],
    independent: "pending",
    ci: "pending",
  });
  const review = await send("report", snapshot);
  assert.equal(review.waits.review, 1);
  assert.equal(review.waits.ci, 1);
  assert.ok(["ci", "review", "permissions"].includes(review.bottleneck));
  let last = review;
  let version = waiting.version + 1;
  for (const pr of prs) {
    last = await send("hold", {
      key: waiting.key,
      version,
      ...pr,
      reason: "pause",
      until: "approval",
    });
    version = last.version;
  }
  const held = await send("report", snapshot);
  assert.equal(held.held.length, 2);
  assert.equal(held.waits.ci, 0);
  assert.equal(held.waits.review, 0);
  assert.equal(held.bottleneck, "permissions");
  await record(blocked, "released", { note: "No live task or claim" });
  const finished = await main(["dashboard", dir]);
  assert.equal(finished.waits.permissions, 0);
  assert.equal(finished.bottleneck, null);
  assert.equal(finished.pullRequests.averageMs, null);
});

test("keep unknown PR times out of the average and report a single URL only once", async (t) => {
  const { plan, record, send } = await setup(t);
  const m = machine("a", 2);
  const { launch } = await plan([m], [issue("a"), issue("b")]);
  for (const job of launch) {
    const running = await record(job, "running", {
      taskId: job.key,
      threadId: job.key,
    });
    await record(running, "done", {
      outcome: "merged",
      note: "verified",
      prs: [{ url: "one", head: "sha" }],
    });
  }
  const report = await send("report", { machines: [m] });
  assert.equal(report.merged, 2);
  assert.equal(report.pullRequests.merged, 1);
  assert.equal(report.pullRequests.missingMergeTime, 1);
  assert.equal(report.pullRequests.averageMs, null);
  assert.equal(report.pullRequests.timed, 0);
});

test("fresh check results clear earlier wait labels and resource pressure triggers an update", async (t) => {
  const { send, waiting, prs } = await waitingForReviews(t);
  const { key, version } = waiting;
  const machines = [machine("a", 4, { samples: [sample(Date.now())] })];
  await send("report", { machines });
  let current = version;
  for (const pr of prs) {
    const seen = await send("observe", {
      key,
      version: current,
      ...pr,
      ci: "passed",
    });
    current = seen.version;
  }
  const cleared = await send("report", { machines });
  assert.equal(cleared.waits.ci, 0);
  machines[0].samples = [sample(Date.now(), { idleFraction: 0 })];
  const pressure = await send("report", { machines });
  assert.ok(pressure.machines[0].exhausted.includes("cpu"));
  assert.deepEqual(await send("report", { machines }), { changed: false });
});

test("a legacy merged job lacking per-PR data reports missing coverage", async (t) => {
  const { dir } = await setup(t);
  writeFileSync(
    join(dir, "jobs.json"),
    JSON.stringify({
      "issue:old": {
        state: "done",
        version: 1,
        timeline: [
          {
            at: Date.now(),
            version: 1,
            owner: "a",
            state: "done",
            outcome: "merged",
            retries: 0,
          },
        ],
      },
    }),
  );
  const { merged, untrackedMerges } = await main(["dashboard", dir]);
  assert.equal(merged, 1);
  assert.equal(untrackedMerges, 1);
});

test("intake limits persist across refills and never count cached input twice", async (t) => {
  const { dir, send } = await setup(t);
  const snapshot = {
    machines: [machine("linux", 8)],
    candidates: [issue("A"), issue("B")],
    maxStarts: 8,
  };
  const usage = {
    input: 479010532,
    cached: 468312807,
    output: 1416144,
    usd: 166.76,
    partial: true,
  };
  const budget = await send("limits", { maxActiveIssues: 1, usage });
  assert.equal(budget.tokens, 480426676);
  assert.equal((await send("next", snapshot)).launch.length, 1);
  assert.equal((await send("next", snapshot)).launch.length, 0);
  await send("limits", { maxActiveIssues: 6, maxUsd: 300 });
  assert.equal((await send("next", snapshot)).launch.length, 0);
  await send("limits", { usage: { ...usage, partial: false }, maxUsd: 150 });
  assert.equal((await send("next", snapshot)).launch.length, 0);
  await send("limits", { maxUsd: 300, reviewQuota: true });
  assert.equal((await send("next", snapshot)).launch.length, 1);
  await send("limits", { reviewQuota: false });
  assert.equal((await send("next", snapshot)).launch.length, 0);
  await assert.rejects(
    send("limits", { usage: { ...usage, cached: usage.input + 1 } }),
  );
  await main(["stop", dir]);
  await assert.rejects(send("plan", snapshot), /stopped/);
  await assert.rejects(send("next", snapshot), /stopped/);
  assert.equal((await main(["budget", dir])).stopped, true);
});

test("only acknowledged repairs consume each independent PR's allowance", async (t) => {
  const { send, record, plan, dir } = await setup(t);
  const machines = [machine("linux", 2)];
  const [first] = (await plan(machines, [issue("A")])).launch;
  let running = await record(first, "running", {
    taskId: "initial",
    threadId: "worker",
  });
  const key = first.key;
  const repairUrls = ["pr1", "pr2"];
  const rounds = async (url) =>
    (await main(["pr", dir, url])).repairRounds ?? 0;
  await send("limits", { maxActiveIssues: 1 });
  for (let i = 0; i <= 10; i++) {
    const prs = repairUrls.map((url) => ({ url, head: "sha" + i }));
    let { version } = await record(running, "waiting", { note: "review", prs });
    for (const pr of prs)
      ({ version } = await send("observe", {
        key,
        version,
        ...pr,
        state: "open",
        independent: "failed",
      }));
    const wake = { key, version, prs, repairUrls, note: "fix regressions" };
    if (i >= 2) {
      if (i === 2) await assert.rejects(send("wake", wake), /Reassess/);
      wake.reassessment =
        "Reproduced both remaining regressions, fixes fit budget";
    }
    if (i === 10) {
      await assert.rejects(send("wake", wake), /Repair limit/);
      break;
    }
    if (i === 0) {
      const ready = await send("wake", wake);
      const waiting = await send("observe", {
        key,
        version: ready.version,
        ...prs[0],
        ci: "pending",
      });
      assert.equal((await main(["status", dir]))[key].state, "waiting");
      assert.equal((await main(["status", dir]))[key].note, wake.note);
      wake.version = waiting.version;
      assert.equal(await rounds("pr1"), 0);
      await assert.rejects(
        send("wake", { ...wake, repairUrls: ["pr1", "pr1"] }),
        /repair URLs/,
      );
    }
    await send("wake", wake);
    const { launch } = await send("next", {
      machines,
      candidates: [issue("B")],
      maxStarts: 2,
    });
    assert.deepEqual(
      launch.map((x) => x.key),
      [key],
    );
    assert.deepEqual(launch[0].repairUrls, repairUrls);
    assert.equal(await rounds("pr1"), i);
    const result = { taskId: "task" + i, threadId: "worker" };
    let versionToAck = launch[0].version;
    if (i === 0 || i === 1) {
      const blocked = await record(
        { ...launch[0], taskId: running.taskId },
        "blocked",
        { note: "delivery uncertain" },
      );
      if (i === 1) {
        running = await record(blocked, "running", result);
        assert.equal(await rounds("pr1"), i + 1);
        continue;
      }
      await record(blocked, "ready", { note: "delivery failed" });
      const retry = await send("next", {
        machines,
        candidates: [],
        maxStarts: 1,
      });
      assert.deepEqual(retry.launch[0].repairUrls, repairUrls);
      versionToAck = retry.launch[0].version;
    }
    const ack = await send("ack", { key, version: versionToAck, result });
    running = { ...ack, taskId: result.taskId };
    for (const url of repairUrls) assert.equal(await rounds(url), i + 1);
  }
  const current = (await main(["status", dir]))[key];
  assert.equal(current.reassessments.pr1.round, 10);
  const parked = await record(current, "parked", {
    stopped: true,
    note: "transfer",
  });
  await assert.rejects(
    record(parked, "transfer", {
      note: "verified",
      destination: "b",
      revision: "sha10",
      recoverable: true,
      repairUrls,
    }),
    /Repair limit/,
  );
  await record(parked, "transfer", {
    note: "verified",
    destination: "b",
    revision: "sha10",
    recoverable: true,
  });
  await plan([machine("b", 1)], []);
  assert.equal(await rounds("pr2"), 10);
});

test("quota exhaustion does not block repairs, waits or new intake", async (t) => {
  const { send, record, plan, dir } = await setup(t);
  const [first] = (await plan([machine("a", 1)], [issue("A")])).launch;
  const running = await record(first, "running", {
    taskId: "task",
    threadId: "owner",
  });
  const prs = [{ url: "pr", head: "sha" }];
  const waiting = await record(running, "waiting", { note: "checks", prs });
  const { key, version } = await send("observe", {
    key: first.key,
    version: waiting.version,
    ...prs[0],
    state: "open",
    codex: "quota",
  });
  assert.equal((await main(["dashboard", dir])).waits.reviewQuota, undefined);
  const ready = await send("wake", {
    key,
    version,
    prs,
    repairUrls: ["pr"],
    note: "fix ci despite codex quota",
  });
  assert.equal(ready.state, "ready");
  await send("limits", { reviewQuota: true });
  const planned = await plan([machine("a", 2)], [issue("B")]);
  assert.deepEqual(
    planned.launch.map((job) => job.key),
    [first.key, "issue:B"],
  );
});

test("parked assignments retain disk but free intake, including after recovery", async (t) => {
  const { send, plan, record, dir } = await setup(t);
  const hosts = [machine("a", 3)];
  await send("limits", { maxActiveIssues: 1 });
  const [first] = (await plan(hosts, [issue("A")])).launch;
  await record(first, "parked", {
    stopped: true,
    note: "Awaiting a product decision",
  });
  const budget = await main(["budget", dir]);
  assert.equal(budget.activeIssues, 0);
  assert.deepEqual(budget.parked, { count: 1, diskGiB: 3 });
  const launch = (
    await plan(hosts, [issue("B"), { kind: "ci", cause: "test", ...cost }])
  ).launch;
  assert.equal(launch.length, 2);
  assert.equal((await main(["budget", dir])).activeIssues, 1);
  assert.equal(
    (await main(["dashboard", dir])).machines[0].reserved.diskGiB,
    9,
  );
});

test("finished PR sets free intake only until their worker resumes", async (t) => {
  const { send, plan, record, dir } = await setup(t);
  const hosts = [machine("a", 2)];
  const [first] = (await plan(hosts, [issue("A")])).launch;
  const running = await record(first, "running", {
    taskId: "task",
    threadId: "owner",
  });
  const prs = [{ url: "pr", head: "head" }];
  const { key, version } = await record(running, "waiting", {
    note: "checks",
    prs,
  });
  const held = await send("hold", {
    key,
    version,
    ...prs[0],
    reason: "defer",
    until: "human",
  });
  const active = async () => (await main(["budget", dir])).activeIssues;
  assert.equal(await active(), 0);
  let state = await send("resume", {
    key,
    version: held.version,
    ...prs[0],
    note: "approved",
  });
  assert.equal(await active(), 1);
  for (const value of ["closed", "merged"]) {
    state = await send("observe", {
      key,
      version: state.version,
      ...prs[0],
      state: value,
    });
    assert.equal(await active(), 0);
  }
  await send("wake", { key, version: state.version, prs, note: "verify" });
  await send("limits", { maxActiveIssues: 1 });
  const { launch } = await plan(hosts, [issue("B")]);
  assert.equal(launch.length, 1);
  await record(launch[0], "running", { taskId: "verify", threadId: "owner" });
  assert.equal(await active(), 1);
});

test("stop fences both delayed wake and resume", async (t) => {
  const { dir, send } = await setup(t);
  await main(["stop", dir]);
  for (const action of ["wake", "resume"])
    await assert.rejects(send(action, {}), /Run stopped/);
});

test("a transferred repair is sent and counted on its destination", async (t) => {
  const { send, dir, record, plan } = await setup(t);
  const [job] = (await plan([machine("a", 1)], [issue("A")])).launch;
  const running = await record(job, "running", {
    taskId: "source",
    threadId: "source",
  });
  const pr = { url: "pr", head: "sha" };
  const parked = await record(running, "parked", {
    note: "offline",
    stopped: true,
    prs: [pr],
  });
  const { key, version } = await send("observe", {
    key: job.key,
    version: parked.version,
    ...pr,
    state: "open",
    ci: "failed",
  });
  await record({ ...parked, version }, "transfer", {
    note: "confirmed",
    revision: "sha",
    destination: "b",
    recoverable: true,
    repairUrls: ["pr"],
  });
  const { launch } = await send("next", {
    machines: [machine("b", 1)],
    candidates: [],
    maxStarts: 1,
  });
  assert.deepEqual(launch[0].repairUrls, ["pr"]);
  await send("ack", {
    key,
    version: launch[0].version,
    result: { taskId: "dest", childThreadId: "dest" },
  });
  assert.equal((await main(["pr", dir, "pr"])).repairRounds, 1);
});

test("same-host transfer escalates a parked deepseek worker to an eligible stronger model", async (t) => {
  const { send, dir, record, plan } = await setup(t);
  const host = machine("a", 2, { profiles: ["deepseek", "sonnet", "astra"] });
  const [job] = (await plan([host], [issue("A", 1, { tier: "standard" })]))
    .launch;
  assert.equal(job.profile, "deepseek");
  const running = await record(job, "running", {
    taskId: "ds-task",
    threadId: "ds-thread",
  });
  const pr = { url: "pr", head: "sha1" };
  const parked = await record(running, "parked", {
    note: "Stopped after repeated defect findings",
    stopped: true,
    prs: [pr],
  });
  const { key, version } = await send("observe", {
    key: job.key,
    version: parked.version,
    ...pr,
    state: "open",
    codex: "failed",
  });
  await assert.rejects(
    record({ ...parked, version }, "transfer", {
      note: "Advanced still allows deepseek",
      destination: "a",
      tier: "advanced",
      revision: "sha1",
      recoverable: true,
    }),
    /destination/,
  );
  await record({ ...parked, version }, "transfer", {
    note: "Escalate after second consecutive defect repair",
    destination: "a",
    tier: "complex",
    revision: "sha1",
    recoverable: true,
    repairUrls: ["pr"],
  });
  const { launch } = await send("next", {
    machines: [host],
    candidates: [],
    maxStarts: 1,
  });
  assert.equal(launch.length, 1);
  assert.equal(launch[0].owner, "a");
  assert.equal(launch[0].tier, "complex");
  assert.equal(launch[0].profile, "sonnet");
  assert.equal(launch[0].threadId, undefined);
  assert.equal(launch[0].handoff.threadId, "ds-thread");
  assert.deepEqual(launch[0].repairUrls, ["pr"]);
  await send("ack", {
    key,
    version: launch[0].version,
    result: { taskId: "sonnet-task", childThreadId: "sonnet-thread" },
  });
  assert.equal((await main(["pr", dir, "pr"])).repairRounds, 1);
});

test("publish new cost evidence once even when the queue has not moved", async (t) => {
  const { send } = await setup(t);
  const snapshot = { machines: [machine("a", 1)] };
  await send("report", snapshot);
  const usage = {
    input: 1000,
    output: 50,
    cached: 900,
    partial: false,
    usd: 0.12,
  };
  await send("limits", { usage });
  const report = await send("report", snapshot);
  assert.deepEqual(report.budget.usage, usage);
  await send("limits", { usage });
  assert.deepEqual(await send("report", snapshot), { changed: false });
});

test("intake follows slots and distinct CI and review waits across refills", async (t) => {
  const { dir, send, record, plan } = await setup(t);
  const hosts = [machine("a", 8, { diskGiB: 100 })];
  const initial = await plan(
    hosts,
    Array.from({ length: 8 }, (_, i) => issue("old" + i)),
  );
  assert.equal(initial.launch.length, 8);
  for (const [i, job] of initial.launch.entries()) {
    const running = await record(job, "running", {
      taskId: "task" + i,
      threadId: "worker" + i,
    });
    const pr = { url: "pr" + i, head: "sha" };
    const waiting = await record(running, "waiting", {
      note: "pending",
      prs: [pr],
    });
    await send("observe", {
      key: job.key,
      version: waiting.version,
      ...pr,
      state: "open",
      ci: i < 5 ? "pending" : "passed",
      independent: i >= 3 ? "pending" : "passed",
    });
  }
  const machines = [machine("a", 5, { diskGiB: 100 })];
  const candidates = Array.from({ length: 8 }, (_, i) => issue("new" + i));
  const snapshot = { machines, candidates, maxStarts: 8 };
  const input = join(dir, "intake.json");
  writeFileSync(input, JSON.stringify(snapshot));
  const result = await main(["intake", dir, input]);
  assert.equal(result.free, 5);
  assert.equal(result.slots, 5);
  assert.equal(result.backlog, 8);
  assert.equal(result.pressure, 3);
  assert.equal(result.newIssues, 2);
  const paused = await send("next", snapshot);
  assert.equal(paused.launch.length, 2);
  assert.equal(paused.refill, null);
  assert.equal((await send("next", snapshot)).launch.length, 0);
  assert.equal((await main(["intake", dir, input])).newIssues, 0);
  assert.equal((await plan(hosts, candidates, 8, 1)).launch.length, 1);
});

test("existing work resumes above the optional intake threshold", async (t) => {
  const { send, plan, record, dir } = await setup(t);
  const hosts = [machine("a", 3)];
  await send("limits", { maxActiveIssues: 1 });
  const [a] = (await plan(hosts, [issue("A")])).launch;
  const owner = await record(a, "running", {
    threadId: "worker",
    taskId: "task",
  });
  const parked = await record(owner, "parked", {
    note: "waiting for input",
    stopped: true,
  });
  assert.equal((await plan(hosts, [issue("B")])).launch.length, 1);
  await send("wake", { key: a.key, version: parked.version, note: "answered" });
  assert.deepEqual(
    (await plan(hosts, [issue("C")])).launch.map((job) => job.key),
    [a.key],
  );
  assert.equal((await main(["budget", dir])).activeIssues, 2);
});

test("pr reads multiple URLs in one call while keeping single-URL object output", async (t) => {
  const { dir, plan, record } = await setup(t);
  const [a, b] = (await plan([machine("a", 2)], [issue("A"), issue("B")]))
    .launch;
  const runA = await record(a, "running", { taskId: "tA", threadId: "wA" });
  const runB = await record(b, "running", { taskId: "tB", threadId: "wB" });
  await record(runA, "waiting", {
    note: "ci",
    prs: [{ url: "https://github.com/delinoio/mono/pull/1", head: "sha1" }],
  });
  await record(runB, "waiting", {
    note: "ci",
    prs: [{ url: "https://github.com/delinoio/mono/pull/2", head: "sha2" }],
  });
  const single = await main([
    "pr",
    dir,
    "https://github.com/delinoio/mono/pull/1",
  ]);
  assert.equal(Array.isArray(single), false);
  assert.equal(single.key, "issue:A");
  const many = await main([
    "pr",
    dir,
    "https://github.com/delinoio/mono/pull/1",
    "https://github.com/delinoio/mono/pull/2",
  ]);
  assert.equal(Array.isArray(many), true);
  assert.deepEqual(
    many.map((item) => [item.key, item.head]),
    [
      ["issue:A", "sha1"],
      ["issue:B", "sha2"],
    ],
  );
});

test("active returns compact unfinished assignments without timelines", async (t) => {
  const { dir, plan, record } = await setup(t);
  const [a, b] = (await plan([machine("a", 2)], [issue("A"), issue("B")]))
    .launch;
  const runA = await record(a, "running", { taskId: "tA", threadId: "wA" });
  const runB = await record(b, "running", { taskId: "tB", threadId: "wB" });
  await record(runA, "waiting", {
    note: "ci",
    prs: [{ url: "https://github.com/delinoio/mono/pull/1", head: "sha1" }],
  });
  await record(runB, "done", { outcome: "already-fixed", note: "landed" });
  const list = await main(["active", dir]);
  assert.deepEqual(list, [
    {
      key: "issue:A",
      version: 3,
      state: "waiting",
      owner: "a",
      tier: "standard",
      profile: "deepseek",
      taskId: "tA",
      threadId: "wA",
      prs: [{ url: "https://github.com/delinoio/mono/pull/1", head: "sha1" }],
      note: "ci",
    },
  ]);
  assert.equal("timeline" in list[0], false);
});

test("batch applies chained wake transitions and report atomically", async (t) => {
  const { dir, send, status } = await setup(t);
  const snapFile = join(dir, "snapshot.json");
  const snapshot = {
    machines: [machine("a", 2)],
    candidates: [issue("A"), issue("B")],
    maxStarts: 2,
  };
  writeFileSync(snapFile, JSON.stringify(snapshot));
  const [planned, report1] = await send("batch", [
    { op: "next", snapshot: snapFile },
    { op: "report", snapshot: snapFile },
  ]);
  assert.equal(planned.launch.length, 2);
  assert.equal(report1.changed, true);

  const [a, b] = planned.launch;
  const prUrl = "https://github.com/delinoio/mono/pull/10";
  const [ackA, ackB, doneA, obsA, wakeA, nextLaunch] = await send("batch", [
    {
      op: "ack",
      key: a.key,
      version: a.version,
      result: { taskId: "tA1", childThreadId: "wA" },
    },
    {
      op: "ack",
      key: b.key,
      version: b.version,
      result: { taskId: "tB1", childThreadId: "wB" },
    },
    {
      op: "complete",
      key: a.key,
      version: "prev",
      state: "waiting",
      note: "PR opened",
      prs: [{ url: prUrl, head: "sha1" }],
      result: {
        taskId: "tA1",
        childThreadId: "wA",
        status: "completed",
        workState: "result_available",
        hasPendingChildRuns: false,
        hasPendingQuestion: false,
        pendingApproval: null,
      },
    },
    {
      op: "observe",
      key: a.key,
      version: "prev",
      url: prUrl,
      head: "sha1",
      state: "open",
      ci: "failed",
    },
    {
      op: "wake",
      key: a.key,
      version: "prev",
      note: "Repair CI failure",
      prs: [{ url: prUrl, head: "sha1" }],
      repairUrls: [prUrl],
    },
    {
      op: "next",
      snapshot: { machines: [machine("a", 2)], candidates: [], maxStarts: 2 },
    },
  ]);
  assert.equal(ackA.state, "running");
  assert.equal(ackB.state, "running");
  assert.equal(doneA.state, "waiting");
  assert.deepEqual(obsA.changed, ["state", "ci"]);
  assert.equal(wakeA.state, "ready");
  assert.equal(nextLaunch.launch.length, 1);
  assert.equal(nextLaunch.launch[0].key, a.key);
  assert.deepEqual(nextLaunch.launch[0].repairUrls, [prUrl]);

  const saved = await status();
  assert.equal(saved[a.key].state, "launching");
  assert.equal(saved[a.key].version, nextLaunch.launch[0].version);
  assert.equal(saved[b.key].state, "running");
});

test("macOS probes count reclaimable memory and fall back to os.freemem", () => {
  const vmStat = [
    "Mach Virtual Memory Statistics: (page size of 16384 bytes)",
    "Pages free:                               1000.",
    "Pages active:                             5000.",
    "Pages inactive:                           2000.",
    "Pages speculative:                         300.",
    "Pages throttled:                             0.",
    "Pages wired down:                         4000.",
    "Pages purgeable:                           700.",
    "",
  ].join("\n");
  assert.equal(parseVmStat(vmStat), (1000 + 2000 + 300) * 16384);
  assert.equal(parseVmStat("Mach Virtual Memory Statistics:"), null);
  assert.equal(
    parseVmStat(
      "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 10.\n",
    ),
    null,
  );

  assert.equal(
    availableMemoryBytes({
      currentPlatform: "darwin",
      readVmStat: () => vmStat,
      fallback: () => 123,
    }),
    (1000 + 2000 + 300) * 16384,
  );
  assert.equal(
    availableMemoryBytes({
      currentPlatform: "darwin",
      readVmStat: () => {
        throw new Error("vm_stat missing");
      },
      fallback: () => 456,
    }),
    456,
  );
  assert.equal(
    availableMemoryBytes({
      currentPlatform: "darwin",
      readVmStat: () => "unexpected output",
      fallback: () => 789,
    }),
    789,
  );
  let called = false;
  assert.equal(
    availableMemoryBytes({
      currentPlatform: "linux",
      readVmStat: () => {
        called = true;
        return vmStat;
      },
      fallback: () => 321,
    }),
    321,
  );
  assert.equal(called, false);
});

test("CPU idle headroom is sampled over time and capped by the load average", () => {
  assert.equal(effectiveIdleFraction(null, 0, 8), null);
  assert.equal(effectiveIdleFraction(0.8, 0, 8), 0.8);
  assert.equal(effectiveIdleFraction(0.8, 4, 8), 0.5);
  assert.equal(effectiveIdleFraction(0.2, 4, 8), 0.2);
  assert.equal(effectiveIdleFraction(0.9, 16, 8), 0);
  assert.equal(effectiveIdleFraction(0.75, 0.5, 8), 0.75);
  assert.equal(effectiveIdleFraction(1.2, 0, 8), 1);
  assert.equal(effectiveIdleFraction(-0.2, 0, 8), 0);
  assert.equal(effectiveIdleFraction(0.8, Number.POSITIVE_INFINITY, 8), 0.8);
  assert.equal(effectiveIdleFraction(0.8, 4, 0), 0.8);
  // Host-wide load is normalized by the host CPU count, not a restricted
  // worker's availableParallelism() ceiling.
  assert.equal(effectiveIdleFraction(0.9, 8, 4, 64), 0.875);
  assert.equal(effectiveIdleFraction(0.9, 80, 4, 64), 0);
});

test("batch rolls back all mutations on error and enforces stopped fence", async (t) => {
  const { dir, send, status, plan, record } = await setup(t);
  const [a] = (await plan([machine("a", 2)], [issue("A")])).launch;
  const running = await record(a, "running", { taskId: "t1", threadId: "w1" });
  const before = await status();

  await assert.rejects(
    send("batch", [
      {
        op: "record",
        key: a.key,
        version: running.version,
        taskId: "t1",
        state: "waiting",
        prs: [{ url: "https://github.com/delinoio/mono/pull/1", head: "sha1" }],
        note: "waiting",
      },
      {
        op: "report",
        snapshot: { machines: [machine("a", 2)], candidates: [], maxStarts: 2 },
      },
      { op: "wake", key: "issue:missing", version: "prev", note: "bad" },
    ]),
    /No prior version in batch/,
  );
  assert.deepEqual(await status(), before);

  await main(["stop", dir]);
  await assert.rejects(
    send("batch", [
      {
        op: "next",
        snapshot: { machines: [machine("a", 2)], candidates: [], maxStarts: 2 },
      },
    ]),
    /Run stopped/,
  );
});
