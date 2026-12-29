// SPDX-License-Identifier: Apache-2.0
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  renameSync,
  rmdirSync,
  statfsSync,
  writeFileSync,
} from "node:fs";
import {
  arch,
  availableParallelism,
  cpus,
  freemem,
  platform,
  tmpdir,
  totalmem,
} from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { isWorkspaceCli } from "../../../../scripts/ci/workspace-node.mjs";

const resources = ["cpu", "memoryGiB", "diskGiB"];
const transitions = {
  launching: ["running", "blocked", "parked", "released"],
  running: ["waiting", "blocked", "parked", "released", "done"],
  waiting: ["ready", "blocked", "parked", "released", "done"],
  ready: ["waiting", "blocked", "parked", "released", "done"],
  blocked: ["ready", "parked", "released", "done", "running"],
  parked: ["ready", "transfer", "released", "done"],
  transfer: ["parked", "released", "done"],
  released: ["retry"],
  done: ["retry"],
};

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function text(value) {
  return typeof value === "string" && value.trim().length > 0;
}

function cpuTimes() {
  const times = cpus().map((cpu) => cpu.times);
  return {
    idle: times.reduce((n, t) => n + t.idle, 0),
    total: times.flatMap(Object.values).reduce((a, b) => a + b, 0),
  };
}

async function probe() {
  const before = cpuTimes();
  await delay(500);
  const after = cpuTimes();
  const elapsed = after.total - before.total;
  const disk = statfsSync(".");
  const gib = (bytes) => Math.floor(bytes / 2 ** 20) / 1024;
  return {
    platform: platform(),
    arch: arch(),
    cpu: availableParallelism(),
    idleFraction: elapsed > 0 ? (after.idle - before.idle) / elapsed : null,
    totalGiB: gib(totalmem()),
    freeGiB: gib(freemem()),
    diskGiB: gib(disk.bavail * disk.bsize),
  };
}

function validateBudget(item, machine) {
  check(
    resources.every(
      (k) => Number.isFinite(item[k]) && (machine ? item[k] >= 0 : item[k] > 0),
    ),
    "Expected CPU, memoryGiB and diskGiB budgets",
  );
  check(
    Array.isArray(item.tags) && item.tags.every(text),
    "Expected capability tags",
  );
  if (machine)
    check(
      text(item.id) && Number.isSafeInteger(item.slots) && item.slots >= 0,
      "Expected environment ID and slot count",
    );
}

function charge(machine, job, computing, count = 1) {
  machine.diskGiB -= count * job.diskGiB;
  if (computing) {
    machine.cpu -= count * job.cpu;
    machine.memoryGiB -= count * job.memoryGiB;
    machine.slots -= count;
  }
}

function fits(machine, job) {
  return (
    machine.slots > 0 &&
    resources.every((k) => machine[k] >= job[k]) &&
    job.tags.every((tag) => machine.tags.includes(tag))
  );
}

function candidate(row) {
  const { tags, cpu, memoryGiB, diskGiB } = row;
  const cost = { tags, cpu, memoryGiB, diskGiB };
  validateBudget(cost, false);
  if (row.kind === "ci") {
    check(text(row.cause), "Missing confirmed main CI cause");
    return { ...cost, key: "ci:" + row.cause, rank: 0, time: 0 };
  }
  check(row.kind === "issue" && text(row.id), "Expected issue ID");
  check(
    Number.isInteger(row.priority) && row.priority >= 0 && row.priority <= 4,
    "Invalid priority",
  );
  const time = Date.parse(row.createdAt);
  check(Number.isFinite(time), "Invalid creation time");
  return { ...cost, key: "issue:" + row.id, rank: row.priority || 5, time };
}

function plan(jobs, input) {
  const { machines, candidates, maxStarts, maxNewIssues = maxStarts } = input;
  check(
    Number.isSafeInteger(maxNewIssues) && maxNewIssues >= 0,
    "Expected a nonnegative new issue limit",
  );
  check(
    Number.isSafeInteger(maxStarts) && maxStarts >= 0,
    "Expected available agent slots",
  );
  const pool = new Map();
  for (const m of machines) {
    validateBudget(m, true);
    check(!pool.has(m.id), "Duplicate environment");
    pool.set(m.id, { ...m });
  }
  const queue = new Map();
  for (const job of Object.values(jobs)) {
    if (["done", "released", "retry"].includes(job.state)) continue;
    const machine = pool.get(job.owner);
    if (machine)
      charge(
        machine,
        job,
        ["launching", "running", "blocked"].includes(job.state),
      );
    // Same-host continuations reuse disk. A transfer needs a second checkout.
    if (job.state === "transfer")
      queue.set(job.key, { ...job, owner: job.destination, rank: -1, time: 0 });
    if (job.state === "ready")
      queue.set(job.key, {
        ...job,
        diskGiB: 0,
        rank: job.mergeReady ? -2 : -1,
        time: 0,
      });
  }
  for (const row of candidates) {
    if (row.kind === "issue" && (row.team !== "AI" || row.state !== "Todo"))
      continue;
    const job = candidate(row);
    if (jobs[job.key] && jobs[job.key].state !== "retry") continue;
    queue.set(job.key, job);
  }

  const ordered = [...queue.values()].sort(
    (a, b) => a.rank - b.rank || a.time - b.time || a.key.localeCompare(b.key),
  );
  const eligible = (job) =>
    [...pool.values()].filter(
      (m) => (!job.owner || m.id === job.owner) && fits(m, job),
    );

  const isNewIssue = (job) => !job.owner && job.key.startsWith("issue:");
  // Leave room for work that can run only on one machine when placing portable work.
  const demand = new Map();
  for (const job of ordered) {
    if (maxNewIssues === 0 && isNewIssue(job)) continue;
    const choices = eligible(job);
    if (choices.length === 1) {
      const m = choices[0];
      job.only = m.id;
      if (!demand.has(m.id))
        demand.set(m.id, { slots: 0, cpu: 0, memoryGiB: 0, diskGiB: 0 });
      charge(demand.get(m.id), job, true, -1);
    }
  }
  const launch = [];
  let newIssues = 0;
  const deferred = [];
  for (const job of ordered) {
    if (launch.length >= maxStarts) break;
    if (isNewIssue(job) && newIssues >= maxNewIssues) break;
    if (job.only) charge(demand.get(job.only), job, true);
    const room = (m) => {
      const spare = (key) => m[key] - (demand.get(m.id)?.[key] ?? 0);
      return Math.min(
        spare("slots"),
        ...resources
          .filter((k) => job[k] > 0)
          .map((k) => Math.floor(spare(k) / job[k])),
      );
    };
    const [machine] = eligible(job).sort((a, b) => room(b) - room(a));
    if (!machine) {
      deferred.push(job.key);
      continue;
    }
    if (isNewIssue(job)) newIssues++;
    charge(machine, job, true);
    const previous = jobs[job.key];
    const entry = {
      key: job.key,
      owner: machine.id,
      tags: job.tags,
      cpu: job.cpu,
      memoryGiB: job.memoryGiB,
      diskGiB: job.diskGiB,
      ...(previous?.state === "ready" ? previous : {}),
      ...(previous?.state === "transfer"
        ? {
            handoff: {
              from: previous.owner,
              threadId: previous.threadId,
              taskId: previous.taskId,
              revision: previous.revision,
              note: previous.note,
            },
            ...(previous.prs && { prs: previous.prs }),
          }
        : {}),
      ...(previous?.recurrences && { recurrences: previous.recurrences }),
      version: (previous?.version ?? 0) + 1,
      state: "launching",
    };
    delete entry.mergeReady;
    entry.timeline = previous?.timeline ?? [];
    stamp(entry, {
      retries: ["retry", "transfer"].includes(previous?.state) ? 1 : 0,
    });
    jobs[job.key] = entry;
    launch.push(entry);
  }
  return { launch, deferred, remaining: ordered.length - launch.length };
}

function record(jobs, event) {
  const { key, version, state, note } = event;
  const job = jobs[key];
  check(
    Object.hasOwn(jobs, key) && job.version === version,
    "Unknown or stale assignment",
  );
  check(transitions[job.state]?.includes(state), "Invalid transition");
  if (state === "running") {
    check(text(event.taskId) && text(event.threadId), "Missing task or thread");
    check(
      job.state !== "launching" || job.taskId !== event.taskId,
      "Expected a new task for this launch",
    );
    check(
      !job.threadId || job.threadId === event.threadId,
      "Wrong worker thread",
    );
    if (job.handoff)
      check(
        event.taskId !== job.handoff.taskId &&
          event.threadId !== job.handoff.threadId,
        "Transfer needs a new worker",
      );
    job.taskId = event.taskId;
    job.threadId = event.threadId;
  } else {
    check(!job.taskId || event.taskId === job.taskId, "Wrong task");
    check(text(note), "Supply evidence or reason");
    job.note = note;
  }
  if (state === "parked")
    check(event.stopped === true, "Confirm the worker stopped");
  if (state === "transfer") {
    check(
      text(event.destination) &&
        event.destination !== job.owner &&
        text(event.revision) &&
        event.recoverable === true,
      "Supply a different destination and verified checkpoint",
    );
    job.destination = event.destination;
    job.revision = event.revision;
  }
  if (job.state === "transfer") {
    delete job.destination;
    delete job.revision;
  }
  if (job.state === "done") {
    check(
      key.startsWith("ci:") && text(event.runUrl) && text(event.revision),
      "Only a confirmed main CI recurrence can reopen completed work",
    );
    job.recurrences ??= [];
    check(
      !job.recurrences.some((r) => r.runUrl === event.runUrl),
      "Already handled this CI run",
    );
    job.recurrences.push({
      runUrl: event.runUrl,
      revision: event.revision,
      note,
    });
  }
  if (state === "ready") check(job.threadId, "No worker thread to resume");
  if (event.prs !== undefined) {
    check(
      Array.isArray(event.prs) &&
        event.prs.length &&
        event.prs.every((pr) => text(pr.url) && text(pr.head)),
      "Missing PR URL or head",
    );
    job.prs = event.prs.map(({ url, head }) => ({ url, head }));
  }
  if (state === "waiting") check(event.prs, "Supply current PRs");
  delete job.mergeReady;
  if (event.mergeReady === true) {
    check(
      state === "ready" && event.prs,
      "Supply current merge-ready PR heads",
    );
    job.mergeReady = true;
  }
  job.state = state;
  job.version++;
  stamp(job, event);
  return job;
}

// Persist measurements with the transition so rejected or replayed events
// cannot advance counters. Use the coordinator's clock across all hosts.
function stamp(job, { retries = 0, bottleneck, outcome }) {
  check(Number.isSafeInteger(retries) && retries >= 0, "Invalid retry count");
  if (bottleneck !== undefined)
    check(
      [
        "ci",
        "review",
        "permissions",
        "offline",
        "worker",
        "cpu",
        "memory",
        "disk",
        "capacity",
        "other",
      ].includes(bottleneck),
      "Invalid bottleneck",
    );
  if (job.state === "done")
    check(
      ["merged", "already-fixed", "canceled"].includes(outcome),
      "Supply a verified outcome",
    );
  const { owner, state, version } = job;
  job.timeline ??= [];
  const entry = { at: Date.now(), owner, state, version, retries };
  if (bottleneck) entry.bottleneck = bottleneck;
  if (state === "done") entry.outcome = outcome;
  job.timeline.push(entry);
}

function stats(jobs) {
  const now = Date.now();
  let start = now,
    end = 0,
    partial = false;
  const machines = new Map();
  let merged = 0,
    retries = 0;
  for (const job of Object.values(jobs)) {
    const events = job.timeline ?? [];
    if (events[0]?.version !== 1) partial = true;
    for (const [i, event] of events.entries()) {
      const { owner, state, at, bottleneck, outcome } = event;
      const terminal = state === "done" || state === "released";
      const until = terminal ? at : (events[i + 1]?.at ?? now);
      const ms = Math.max(0, until - at);
      start = Math.min(start, at);
      end = Math.max(end, until);
      if (!machines.has(owner))
        machines.set(owner, {
          owner,
          done: 0,
          released: 0,
          merged: 0,
          retries: 0,
          runningMs: 0,
          elapsedMs: 0,
          bottlenecks: {},
        });
      const m = machines.get(owner);
      if (terminal) m[state]++;
      if (outcome === "merged") {
        merged++;
        m.merged++;
      }
      retries += event.retries;
      m.retries += event.retries;
      m.elapsedMs += ms;
      if (state === "running") m.runningMs += ms;
      const reason =
        bottleneck ??
        (["waiting", "blocked", "parked", "ready", "transfer"].includes(state)
          ? state
          : undefined);
      if (reason) {
        const b = (m.bottlenecks[reason] ??= { count: 0, ms: 0 });
        b.count++;
        b.ms += ms;
      }
    }
  }
  const elapsedMs = Math.max(0, end - start);
  for (const m of machines.values()) {
    const finished = m.done + m.released;
    m.successRate = finished ? m.done / finished : null;
  }
  return {
    partial,
    elapsedMs,
    merged,
    mergedPerHour: elapsedMs ? (merged * 3600000) / elapsedMs : null,
    retries,
    machines: [...machines.values()],
  };
}

function read(file) {
  return JSON.parse(readFileSync(file, "utf8"));
}

export async function main(args) {
  const [command, run, input] = args;
  if (command === "probe" && args.length === 1) return probe();
  if (command === "start" && args.length === 1) {
    const dir = mkdtempSync(join(tmpdir(), "fix-many-issues-"));
    writeFileSync(join(dir, "jobs.json"), "{}");
    return dir;
  }
  const usage =
    "Expected probe, start, status RUN, stats RUN, plan RUN INPUT or record RUN EVENT";
  check(run, usage);
  const file = join(run, "jobs.json");
  if (command === "stats" && args.length === 2) return stats(read(file));
  if (command === "status" && args.length === 2) return read(file);
  check(["record", "plan"].includes(command) && args.length === 3, usage);
  const lock = join(run, "writing");
  mkdirSync(lock);
  try {
    const jobs = read(file);
    const result =
      command === "plan" ? plan(jobs, read(input)) : record(jobs, read(input));
    writeFileSync(file + ".new", JSON.stringify(jobs));
    renameSync(file + ".new", file);
    return result;
  } finally {
    rmdirSync(lock);
  }
}

if (isWorkspaceCli(import.meta)) {
  try {
    const result = await main(process.argv.slice(2));
    console.log(typeof result === "string" ? result : JSON.stringify(result));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
