// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import {
  existsSync,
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
  loadavg,
  platform,
  tmpdir,
  totalmem,
} from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { isWorkspaceCli } from "../../../../scripts/ci/workspace-node.mjs";

const resources = ["cpu", "memoryGiB", "diskGiB"];
const providers = {
  deepseek: "opencode",
  carbon: "gemini",
  neon: "gemini",
  terra: "codex",
  astra: "codex",
  sonnet: "claude",
  opus: "claude",
  // Retain these for pinned continuations until older runs have finished.
  sol: "codex",
  "astra-xhigh": "codex",
  "opus-xhigh": "claude",
};
// Ordered from lowest to highest so a stale summary cannot undo an escalation.
const profilesByTier = {
  simple: ["deepseek"],
  standard: ["deepseek"],
  advanced: ["deepseek", "sonnet"],
  complex: ["sonnet", "astra", "terra", "carbon"],
  exceptional: ["astra", "opus", "neon"],
  "high-risk": ["astra", "opus", "neon"],
};
const profilesForNewWork = new Set(Object.values(profilesByTier).flat());

function higherTier(current, proposed) {
  const tiers = Object.keys(profilesByTier);
  check(tiers.includes(proposed), "Invalid model tier");
  return tiers.indexOf(current) > tiers.indexOf(proposed) ? current : proposed;
}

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

// Short tick windows on macOS can report 0% idle or 100% idle during a brief
// scheduling gap. Average over two seconds so the reading reflects sustained
// load, while the load average caps idle headroom when the host is saturated.
const cpuSampleMs = 2000;
const reclaimableVmPages = ["free", "inactive", "speculative"];

function cpuTimes() {
  const times = cpus().map((cpu) => cpu.times);
  return {
    idle: times.reduce((n, t) => n + t.idle, 0),
    total: times.flatMap(Object.values).reduce((a, b) => a + b, 0),
  };
}

// Parse macOS `vm_stat` output. Only free, inactive and speculative pages are
// counted: macOS keeps almost all unused RAM in reclaimable page cache, so
// os.freemem() alone understates available memory. Purgeable pages can overlap
// these states and are left out to avoid double counting.
export function parseVmStat(output) {
  const pageSize = Number(output.match(/page size of (\d+) bytes/)?.[1]);
  if (!Number.isSafeInteger(pageSize) || pageSize <= 0) return null;
  const pages = new Map();
  for (const line of output.split(/\r?\n/)) {
    const match = line.match(/^Pages ([^:]+):\s+(\d+)\.?\s*$/);
    if (match) pages.set(match[1].trim().toLowerCase(), Number(match[2]));
  }
  if (
    !reclaimableVmPages.every((state) =>
      Number.isSafeInteger(pages.get(state)),
    )
  )
    return null;
  return (
    reclaimableVmPages.reduce((total, state) => total + pages.get(state), 0) *
    pageSize
  );
}

export function availableMemoryBytes({
  currentPlatform = platform(),
  readVmStat = () =>
    execFileSync("vm_stat", [], { encoding: "utf8", timeout: 1000 }),
  fallback = freemem,
} = {}) {
  if (currentPlatform === "darwin") {
    try {
      const bytes = parseVmStat(readVmStat());
      if (bytes !== null) return bytes;
    } catch {
      // Keep freemem() as the fallback when vm_stat is missing or fails.
    }
  }
  return fallback();
}

// Bound sampled idle headroom by the 1-minute load average. Sampling alone can
// catch a lull while many runnable threads are still queued; os.loadavg()
// returns zeros on Windows and is ignored there. The load average reports the
// host-wide run queue, so callers pass a matching CPU count when
// availableParallelism() is limited by CPU affinity or a cgroup quota.
export function effectiveIdleFraction(sampledIdle, load1, cpu, loadCpu = cpu) {
  if (!Number.isFinite(sampledIdle)) return null;
  const idle = Math.min(1, Math.max(0, sampledIdle));
  if (
    !Number.isFinite(load1) ||
    !Number.isFinite(loadCpu) ||
    loadCpu <= 0 ||
    load1 <= 0
  )
    return idle;
  return Math.min(idle, Math.max(0, 1 - load1 / loadCpu));
}

async function probe() {
  const before = cpuTimes();
  await delay(cpuSampleMs);
  const after = cpuTimes();
  const elapsed = after.total - before.total;
  const disk = statfsSync(".");
  const gib = (bytes) => Math.floor(bytes / 2 ** 20) / 1024;
  const cpu = availableParallelism();
  // os.cpus() lists the host CPUs in the load average's scope even when this
  // process is restricted to fewer CPUs by affinity or a cgroup quota.
  const loadCpu = cpus().length || cpu;
  const sampledIdle = elapsed > 0 ? (after.idle - before.idle) / elapsed : null;
  const load1 = loadavg()[0];
  return {
    at: Date.now(),
    platform: platform(),
    arch: arch(),
    cpu,
    idleFraction: effectiveIdleFraction(sampledIdle, load1, cpu, loadCpu),
    load1: Number.isFinite(load1) ? Math.round(load1 * 100) / 100 : null,
    totalGiB: gib(totalmem()),
    freeGiB: gib(availableMemoryBytes()),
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

function finished(job) {
  return ["done", "released", "retry"].includes(job.state);
}

function usesCompute(job) {
  return ["launching", "running", "blocked"].includes(job.state);
}

function emptyBudget() {
  return { slots: 0, cpu: 0, memoryGiB: 0, diskGiB: 0 };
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
  const { tags, cpu, memoryGiB, diskGiB, tier } = row;
  const cost = { tags, cpu, memoryGiB, diskGiB, tier };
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

const probeLifetimeMs = 5 * 60 * 1000;

function measuredBudget(sample, now) {
  const { at, cpu, idleFraction, load1, freeGiB, diskGiB } = sample;
  check(
    Number.isSafeInteger(at) &&
      at > 0 &&
      at <= now &&
      Number.isSafeInteger(cpu) &&
      cpu > 0 &&
      (idleFraction === null ||
        (Number.isFinite(idleFraction) &&
          idleFraction >= 0 &&
          idleFraction <= 1)) &&
      (load1 === undefined ||
        load1 === null ||
        (Number.isFinite(load1) && load1 >= 0)) &&
      [freeGiB, diskGiB].every((n) => Number.isFinite(n) && n >= 0),
    "Invalid machine probe",
  );
  return {
    slots: Infinity,
    cpu: Math.round(cpu * idleFraction),
    memoryGiB: freeGiB,
    diskGiB,
  };
}

// Rotate one machine's readings so callers never rewrite the snapshot by hand.
// Two readings replace the stored ones. A single reading joins the latest one.
async function refreshSamples(machines, id, source) {
  const host = machines.find((m) => m.id === id);
  check(host, "Unknown machine in snapshot");
  let readings;
  if (source === undefined) readings = [await probe(), await probe()];
  else readings = [read(source === "-" ? 0 : source)].flat();
  check(
    readings.length === 1 || readings.length === 2,
    "Expected one or two machine probes",
  );
  for (const reading of readings) measuredBudget(reading, Date.now());
  const samples = [...(host.samples ?? []), ...readings].slice(-3);
  check(
    samples.every(({ at }, i) => i === 0 || samples[i - 1].at < at),
    "Expected a newer machine probe",
  );
  host.samples = samples.slice(-2);
}

function capacity(jobs, machines) {
  const now = Date.now();
  const seen = new Set();
  return machines.map((m) => {
    validateBudget(m, true);
    check(
      Array.isArray(m.profiles) &&
        m.profiles.every((p) => text(p) && Object.hasOwn(providers, p)),
      "Invalid machine model profiles",
    );
    check(!seen.has(m.id), "Duplicate environment");
    seen.add(m.id);
    const { slots, cpu, memoryGiB, diskGiB, reviews = [], samples = [] } = m;
    check(Array.isArray(reviews), "Invalid reviewer reservations");
    check(
      Array.isArray(samples) &&
        samples.length <= 2 &&
        (samples.length !== 2 || samples[0].at < samples[1].at),
      "Expected consecutive machine probes",
    );
    const available = { slots, cpu, memoryGiB, diskGiB };
    const workers = Object.values(jobs).filter(
      (job) => job.owner === m.id && !finished(job),
    );
    for (const worker of workers)
      charge(available, worker, usesCompute(worker));
    for (const review of reviews) {
      validateBudget({ ...review, tags: [] }, false);
      charge(available, review, true);
    }
    let idleReason = m.idleReason;
    if (idleReason !== undefined)
      check(text(idleReason), "Expected a machine exclusion reason");
    const latest = samples.at(-1);
    const readings = samples.map((sample) => measuredBudget(sample, now));
    if (latest && now - latest.at > probeLifetimeMs)
      idleReason ??= "stale probe";
    if (latest?.idleFraction === null) idleReason ??= "unknown CPU load";
    const sustained =
      samples.length === 2 &&
      now - samples[0].at <= probeLifetimeMs &&
      samples[0].idleFraction !== null;
    for (const [index, budget] of readings.entries()) {
      if (!sustained && index === 0 && samples.length === 2) continue;
      if (!sustained) budget.slots = 1;
      // Free resources already reflect work running at measurement time.
      // Charge launches that the sample could not have seen on every replan.
      const at = samples[index].at;
      for (const worker of workers) {
        const since = worker.timeline?.at(-1)?.at;
        if (
          worker.state === "launching" ||
          worker.state === "blocked" ||
          since === undefined ||
          since >= at
        )
          charge(budget, worker, usesCompute(worker));
      }
      for (const review of reviews)
        if (!(
          Number.isSafeInteger(review.startedAt) &&
          review.startedAt > 0 &&
          review.startedAt < at
        ))
          charge(budget, review, true);
      for (const key of Object.keys(available))
        available[key] = Math.min(available[key], budget[key]);
    }
    if (idleReason) available.slots = 0;
    for (const key of Object.keys(available))
      available[key] = Math.max(0, available[key]);
    return {
      id: m.id,
      implementations: workers.filter(usesCompute).length,
      reviews: reviews.length,
      available,
      idleReason,
      ...(latest && {
        load: {
          at: latest.at,
          idleFraction: latest.idleFraction,
          ...(latest.load1 !== undefined && { load1: latest.load1 }),
          freeGiB: latest.freeGiB,
          diskGiB: latest.diskGiB,
        },
      }),
    };
  });
}

// Intake limits survive coordinator restarts. Usage is a cumulative snapshot,
// so replaying a measurement cannot charge the same turn twice.
function budget(jobs, limits) {
  const {
    maxActiveIssues,
    maxUsd,
    usage,
    stopped = false,
  } = limits;
  const parked = { count: 0, diskGiB: 0 };
  for (const job of Object.values(jobs)) {
    if (job.state === "parked") {
      parked.count++;
      parked.diskGiB += job.diskGiB;
    }
  }
  const activeIssues = Object.values(jobs).filter(
    (job) =>
      job.key.startsWith("issue:") &&
      !finished(job) &&
      job.state !== "parked" &&
      (job.state !== "waiting" ||
        !job.prs?.length ||
        activePrs(job).some(
          (pr) => !["merged", "closed"].includes(pr.signals?.state),
        )),
  ).length;
  const reasons = [];
  if (stopped) reasons.push("stopped");
  if (maxActiveIssues != null && activeIssues >= maxActiveIssues)
    reasons.push("maxActiveIssues");
  if (maxUsd != null) {
    if (usage?.usd == null || usage.partial) reasons.push("incompleteUsage");
    else if (usage.usd >= maxUsd) reasons.push("maxUsd");
  }
  return {
    ...limits,
    activeIssues,
    parked,
    tokens: usage ? usage.input + usage.output : null,
    reasons,
  };
}

function updateLimits(current, patch) {
  check(
    patch &&
      typeof patch === "object" &&
      !Array.isArray(patch) &&
      Object.keys(patch).every((k) =>
        ["maxActiveIssues", "maxUsd", "usage", "reviewQuota"].includes(k),
      ),
    "Invalid run limits",
  );
  const limits = { ...current, ...patch };
  const { maxActiveIssues, maxUsd, usage, reviewQuota } = limits;
  const count = (n) => Number.isSafeInteger(n) && n >= 0;
  const money = (n) => Number.isFinite(n) && n >= 0;
  check(
    maxActiveIssues == null || count(maxActiveIssues),
    "Invalid issue limit",
  );
  check(maxUsd == null || money(maxUsd), "Invalid USD limit");
  check(
    reviewQuota === undefined || typeof reviewQuota === "boolean",
    "Invalid review quota",
  );
  if (usage !== undefined) {
    check(
      usage &&
        count(usage.input) &&
        count(usage.cached) &&
        usage.cached <= usage.input &&
        count(usage.output) &&
        typeof usage.partial === "boolean" &&
        (usage.usd === null || money(usage.usd)),
      "Invalid cumulative usage",
    );
  }
  return limits;
}

function staleMachines(budgets) {
  return budgets
    .filter(
      (m) =>
        m.idleReason === "stale probe" ||
        m.idleReason === "unknown CPU load",
    )
    .map((m) => m.id);
}

function issueIntake(
  jobs,
  { maxStarts, maxNewIssues = maxStarts },
  limits,
  budgets,
) {
  check(
    Number.isSafeInteger(maxNewIssues) && maxNewIssues >= 0,
    "Expected a nonnegative new issue limit",
  );
  check(
    Number.isSafeInteger(maxStarts) && maxStarts >= 0,
    "Expected available agent slots",
  );
  const current = budget(jobs, limits);
  const free = budgets.reduce((n, m) => n + m.available.slots, 0);
  // A start moves one slot from free to running. Keep that slot in the
  // baseline so immediately replanning cannot evade or double the reduction.
  const slots =
    free +
    budgets.reduce((n, m) => n + (m.idleReason ? 0 : m.implementations), 0);
  let backlog = 0;
  for (const job of Object.values(jobs)) {
    if (job.state !== "waiting" || !activePrs(job)?.length) continue;
    const waits = currentWaits(job);
    if (waits.has("ci") || waits.has("review")) backlog++;
  }
  const pressure = Math.max(0, backlog - slots);
  const newIssues = current.reasons.length
    ? 0
    : Math.min(
        maxStarts,
        maxNewIssues,
        (limits.maxActiveIssues ?? Infinity) - current.activeIssues,
        Math.max(0, free - pressure),
      );
  const needsSample = staleMachines(budgets);
  return {
    free,
    slots,
    backlog,
    pressure,
    newIssues,
    needsSample,
    reasons: current.reasons,
  };
}

// Bound discovery before the next page's costs, tags and tiers are known.
// A shared provider's remaining starts count once across the entire pool.
function refillRequest(pool, providerLimits, allowance) {
  if (allowance <= 0) return null;
  const available = new Set();
  let slots = 0;
  for (const m of pool.values()) {
    if (!m.slots || resources.some((key) => m[key] <= 0)) continue;
    const eligible = m.profiles.filter(
      (profile) =>
        profilesForNewWork.has(profile) &&
        providerLimits.get(providers[profile]) !== 0,
    );
    if (!eligible.length) continue;
    slots += m.slots;
    for (const profile of eligible) available.add(providers[profile]);
  }
  let starts = 0;
  for (const provider of available)
    starts += providerLimits.get(provider) ?? Infinity;
  const newIssues = Math.min(allowance, slots, starts);
  return newIssues ? { newIssues, limit: Math.min(2 * newIssues, 20) } : null;
}

function plan(jobs, input, limits) {
  const { machines, candidates, maxStarts } = input;
  const { maxProviderStarts = {} } = input;
  check(
    maxProviderStarts &&
      typeof maxProviderStarts === "object" &&
      !Array.isArray(maxProviderStarts),
    "Invalid provider limits",
  );
  const providerLimits = new Map(Object.entries(maxProviderStarts));
  for (const [provider, limit] of providerLimits)
    check(
      Object.values(providers).includes(provider) &&
        Number.isSafeInteger(limit) &&
        limit >= 0,
      "Invalid provider start limit",
    );
  const active = new Map();
  const starts = new Map();
  function count(map, profile) {
    const provider = providers[profile];
    if (provider) map.set(provider, (map.get(provider) ?? 0) + 1);
  }
  const budgets = capacity(jobs, machines);
  const intake = issueIntake(jobs, input, limits, budgets);
  const issueLimit = intake.newIssues;
  const pool = new Map(
    machines.map((m, i) => [m.id, { ...m, ...budgets[i].available }]),
  );
  const queue = new Map();
  for (const job of Object.values(jobs)) {
    for (const event of job.timeline ?? [])
      if (event.state === "launching") count(starts, event.profile);
    if (finished(job)) continue;
    if (usesCompute(job)) count(active, job.profile);
    // Same-host continuations reuse disk. A transfer needs a second checkout.
    if (job.state === "transfer")
      queue.set(job.key, {
        ...job,
        tier: job.tier ?? "high-risk",
        owner: job.destination,
        rank: -1,
        time: 0,
      });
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
    job.tier = higherTier(
      queue.get(job.key)?.tier ?? jobs[job.key]?.tier,
      job.tier,
    );
    queue.set(job.key, job);
  }

  const ordered = [...queue.values()].sort(
    (a, b) => a.rank - b.rank || a.time - b.time || a.key.localeCompare(b.key),
  );
  function eligible(job) {
    // Resume only a verified profile. A transfer starts a replacement worker.
    const profiles =
      job.state === "ready" ? [job.profile] : profilesByTier[job.tier];
    const choices = [];
    for (const machine of pool.values()) {
      if ((job.owner && job.owner !== machine.id) || !fits(machine, job))
        continue;
      for (const [index, profile] of profiles.entries()) {
        const provider = providers[profile];
        if (!machine.profiles.includes(profile)) continue;
        if (providerLimits.get(provider) === 0) continue;
        choices.push({ machine, profile, provider, index });
      }
    }
    return choices;
  }

  const isNewIssue = (job) => !job.owner && job.key.startsWith("issue:");
  // Leave room for work that can run only on one machine when placing portable work.
  const demand = new Map();
  const providerDemand = new Map();
  for (const job of ordered) {
    if (issueLimit === 0 && isNewIssue(job)) continue;
    const choices = eligible(job);
    if (!choices.length) continue;
    // Protect scarce starts when an earlier job can use another provider.
    const preferred = choices.reduce((a, b) =>
      a.index <= b.index ? a : b,
    ).provider;
    if (
      providerLimits.has(preferred) &&
      (job.tier === "high-risk" ||
        choices.every((c) => c.provider === preferred))
    ) {
      job.reservedProvider = preferred;
      providerDemand.set(preferred, (providerDemand.get(preferred) ?? 0) + 1);
    }
    if (choices.every((c) => c.machine === choices[0].machine)) {
      const m = choices[0].machine;
      job.only = m.id;
      if (!demand.has(m.id)) demand.set(m.id, emptyBudget());
      charge(demand.get(m.id), job, true, -1);
    }
  }
  const launch = [];
  let newIssues = 0;
  const deferred = [];
  for (const job of ordered) {
    if (launch.length >= maxStarts) break;
    if (isNewIssue(job) && newIssues >= issueLimit) break;
    if (job.only) charge(demand.get(job.only), job, true);
    if (job.reservedProvider)
      providerDemand.set(
        job.reservedProvider,
        providerDemand.get(job.reservedProvider) - 1,
      );
    const scarce = (provider) =>
      (providerLimits.get(provider) ?? Infinity) <=
      (providerDemand.get(provider) ?? 0);
    const room = (m) => {
      const spare = (key) => m[key] - (demand.get(m.id)?.[key] ?? 0);
      return Math.min(
        spare("slots"),
        ...resources
          .filter((k) => job[k] > 0)
          .map((k) => Math.floor(spare(k) / job[k])),
      );
    };
    const [choice] = eligible(job).sort((a, b) => {
      if (job.tier === "high-risk" && a.index !== b.index)
        return a.index - b.index;
      const left = room(a.machine),
        right = room(b.machine);
      const load = (map) =>
        (map.get(a.provider) ?? 0) - (map.get(b.provider) ?? 0);
      return (
        Number(right > 0) - Number(left > 0) ||
        Number(scarce(a.provider)) - Number(scarce(b.provider)) ||
        load(active) ||
        load(starts) ||
        a.index - b.index ||
        right - left
      );
    });
    if (!choice) {
      deferred.push(job.key);
      continue;
    }
    const { machine, profile, provider } = choice;
    count(active, profile);
    count(starts, profile);
    if (providerLimits.has(provider))
      providerLimits.set(provider, providerLimits.get(provider) - 1);
    if (isNewIssue(job)) newIssues++;
    charge(machine, job, true);
    const previous = jobs[job.key];
    const entry = {
      key: job.key,
      owner: machine.id,
      tier: job.tier,
      profile,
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
      ...(previous?.state === "transfer" &&
        previous.pendingRepairs && { pendingRepairs: previous.pendingRepairs }),
      ...(previous?.reassessments && { reassessments: previous.reassessments }),
      ...(previous?.repairs && { repairs: previous.repairs }),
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
    launch.push(
      entry.prs?.some((pr) => pr.hold)
        ? { ...entry, prs: activePrs(entry) }
        : entry,
    );
  }
  const idle = [];
  const launched = new Set(launch.map((job) => job.key));
  const pending = ordered.filter((job) => !launched.has(job.key));
  for (const { id, implementations, reviews, idleReason } of budgets) {
    if (implementations || reviews || launch.some((job) => job.owner === id))
      continue;
    const m = pool.get(id);
    const compatible = pending.filter(
      (job) =>
        (!job.owner || job.owner === id) &&
        job.tags.every((tag) => m.tags.includes(tag)),
    );
    let reason = idleReason;
    if (!reason) {
      if (!pending.length) reason = "no queued work";
      else if (launch.length >= maxStarts) reason = "start limit";
      else if (!compatible.length) reason = "platform or owner";
      else if (
        compatible.every((job) => isNewIssue(job) && newIssues >= issueLimit)
      )
        reason =
          intake.reasons[0] ??
          (intake.backlog > intake.slots
            ? "CI or review backlog"
            : "new issue limit");
      else if (!m.slots) reason = "slots";
      else if (compatible.some((job) => fits(m, job)))
        reason = "profile or provider limit";
      else
        reason =
          resources.find((k) => compatible.every((job) => job[k] > m[k])) ??
          "resources";
    }
    idle.push({ id, reason });
  }
  const freeSlots = [...pool.values()].reduce((n, m) => n + m.slots, 0);
  // Repairs consume starts and slots, but only new issues spend issue intake.
  // The shortlist may be empty even when the next page can fill these slots.
  const refill = refillRequest(
    pool,
    providerLimits,
    Math.min(
      maxStarts - launch.length,
      issueLimit - newIssues,
      freeSlots - intake.pressure,
    ),
  );
  const needsSample = staleMachines(budgets);
  return {
    launch,
    deferred,
    remaining: ordered.length - launch.length,
    refill,
    idle,
    freeSlots,
    needsSample,
  };
}

function assignment(jobs, key, version) {
  const job = jobs[key];
  check(
    Object.hasOwn(jobs, key) && job.version === version,
    "Unknown or stale assignment",
  );
  return job;
}

function activePrs(job) {
  return job.prs?.filter((pr) => !pr.hold);
}

function prepareRepairs(job, event) {
  const { repairUrls: urls, reassessment } = event;
  if (urls !== undefined) {
    check(
      Array.isArray(urls) && urls.length && new Set(urls).size === urls.length,
      "Expected distinct repair URLs",
    );
    for (const url of urls) {
      const pr = activePrs(job)?.find((p) => p.url === url);
      check(pr?.signals?.state === "open", "Expected an open repair target");
      const prior = job.repairs?.[url] ?? 0;
      check(prior < 10, "Repair limit reached");
      check(
        prior < 2 || text(reassessment),
        "Reassess scope before another repair",
      );
      if (prior >= 2) {
        job.reassessments ??= {};
        job.reassessments[url] = {
          head: pr.head,
          round: prior + 1,
          reason: reassessment,
        };
      }
    }
  }
  if (urls) job.pendingRepairs = urls;
}

function record(jobs, event) {
  const { key, version, state, note } = event;
  const job = assignment(jobs, key, version);
  check(transitions[job.state]?.includes(state), "Invalid transition");
  const held = job.prs?.filter((pr) => pr.hold) ?? [];
  if (held.length) {
    check(
      !["released", "done", "transfer"].includes(state),
      "Cannot finish or transfer work with held PRs",
    );
    if (state === "ready") {
      const active = activePrs(job);
      check(
        active.length && sameHeads(active, event.prs),
        "Supply only non-held PR heads",
      );
      check(
        event.independent === true,
        "Confirm remaining PRs are independent",
      );
    }
  }
  if (event.tier !== undefined) job.tier = higherTier(job.tier, event.tier);
  if (state === "running") {
    check(text(event.taskId) && text(event.threadId), "Missing task or thread");
    check(
      (job.state !== "launching" && !job.pendingRepairs) ||
        job.taskId !== event.taskId,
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
    for (const url of job.pendingRepairs ?? []) {
      job.repairs ??= {};
      job.repairs[url] = (job.repairs[url] ?? 0) + 1;
    }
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
    const escalated =
      job.tier !== undefined &&
      job.profile !== undefined &&
      !profilesByTier[job.tier].includes(job.profile);
    check(
      text(event.destination) &&
        (event.destination !== job.owner || escalated) &&
        text(event.revision) &&
        event.recoverable === true,
      "Supply a different destination or model escalation with a verified checkpoint",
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
    check(
      new Set(event.prs.map((pr) => pr.url)).size === event.prs.length,
      "Duplicate PR",
    );
    check(
      !held.some((h) => event.prs.some((p) => p.url === h.url)),
      "Cannot update a held PR",
    );
    const updates = event.prs.map(({ url, head }) => {
      const previous = job.prs?.find(
        (pr) => pr.url === url && pr.head === head,
      );
      return previous ?? { url, head };
    });
    job.prs = [...updates, ...held];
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
  // An uncertain launch can still be acknowledged during reconciliation.
  if (!["blocked", "ready"].includes(state)) delete job.pendingRepairs;
  if (state === "transfer" || state === "ready") prepareRepairs(job, event);
  job.state = state;
  job.version++;
  stamp(job, event);
  return job;
}

// Persist measurements with the transition so rejected or replayed events
// cannot advance counters. Use the coordinator's clock across all hosts.
function stamp(job, { retries = 0, bottleneck, outcome, prs }) {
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
  if (state === "launching" && job.profile) entry.profile = job.profile;
  if (bottleneck) entry.bottleneck = bottleneck;
  if (state === "done") {
    entry.outcome = outcome;
    if (outcome === "merged") entry.prs = mergedPrs(job, prs);
  }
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

// Keep verified per-PR times with the completion, even if a CI cause recurs.
function mergedPrs(job, prs) {
  return (job.prs ?? []).map(({ url }) => {
    const { openedAt, mergedAt } = prs?.find((pr) => pr.url === url) ?? {};
    for (const at of [openedAt, mergedAt]) {
      if (at !== undefined)
        check(
          Number.isSafeInteger(at) && at > 0 && at <= Date.now(),
          "Invalid PR time",
        );
    }
    check(
      openedAt === undefined || mergedAt === undefined || openedAt <= mergedAt,
      "Invalid PR time order",
    );
    return { url, openedAt, mergedAt };
  });
}

function throughput(jobs) {
  const cutoff = Date.now() - 3600000;
  let mergedLastHour = 0,
    untrackedMerges = 0,
    lastHour = 0,
    timed = 0,
    total = 0,
    missingMergeTime = 0;
  const unique = new Map();
  for (const job of Object.values(jobs)) {
    for (const event of job.timeline ?? []) {
      if (event.outcome !== "merged") continue;
      if (event.at > cutoff) mergedLastHour++;
      if (!event.prs?.length) untrackedMerges++;
      for (const pr of event.prs ?? []) {
        const previous = unique.get(pr.url);
        if (
          !previous ||
          (!previous.mergedAt && pr.mergedAt) ||
          (!previous.openedAt && pr.openedAt && pr.mergedAt)
        )
          unique.set(pr.url, pr);
      }
    }
  }
  for (const { openedAt, mergedAt } of unique.values()) {
    if (!mergedAt) missingMergeTime++;
    else if (mergedAt > cutoff) lastHour++;
    if (openedAt && mergedAt) {
      timed++;
      total += mergedAt - openedAt;
    }
  }
  return {
    mergedLastHour,
    untrackedMerges,
    pullRequests: {
      merged: unique.size,
      lastHour,
      timed,
      averageMs: timed ? total / timed : null,
      missingMergeTime,
    },
  };
}

function currentWaits(job) {
  if (!["waiting", "blocked", "parked"].includes(job.state)) return [];
  const reasons = new Set();
  const open = activePrs(job)?.filter(
    (pr) => !["closed", "merged"].includes(pr.signals?.state),
  );
  for (const pr of open ?? []) {
    if (pr.signals?.ci === "pending" || pr.signals?.codspeed === "pending")
      reasons.add("ci");
    if (
      pr.signals?.codex === "pending" ||
      pr.signals?.independent === "pending"
    )
      reasons.add("review");
  }
  const reason = job.timeline?.at(-1)?.bottleneck;
  // A newer observation can supersede the reason recorded on entry to waiting.
  if (reason === "ci" || reason === "review") {
    const known = open?.every(({ signals }) =>
      reason === "ci"
        ? signals?.ci && signals.ci !== "unknown"
        : [signals?.codex, signals?.independent].every(
            (v) => v && v !== "unknown",
          ),
    );
    if (!known && !reasons.size) reasons.add(reason);
  } else if (reason) reasons.add(reason);
  if (!reasons.size) reasons.add(job.state);
  return reasons;
}

function dashboard(jobs) {
  const report = stats(jobs);
  const states = {};
  const held = [];
  const waits = { ci: 0, review: 0, permissions: 0 };
  const reserved = new Map();
  for (const job of Object.values(jobs)) {
    const state =
      job.prs?.length && !activePrs(job).length ? "held" : job.state;
    states[state] = (states[state] ?? 0) + 1;
    if (state !== "held")
      for (const reason of currentWaits(job))
        waits[reason] = (waits[reason] ?? 0) + 1;
    for (const pr of job.prs ?? [])
      if (pr.hold)
        held.push({ key: job.key, url: pr.url, head: pr.head, ...pr.hold });
    if (finished(job)) continue;
    if (!reserved.has(job.owner)) reserved.set(job.owner, emptyBudget());
    charge(reserved.get(job.owner), job, usesCompute(job), -1);
  }
  for (const machine of report.machines) {
    machine.reserved = reserved.get(machine.owner) ?? emptyBudget();
    reserved.delete(machine.owner);
  }
  // A ledger from before metrics may still hold active reservations.
  for (const [owner, budget] of reserved)
    report.machines.push({ owner, reserved: budget });
  const bottleneck =
    Object.keys(waits)
      .filter((reason) => waits[reason] > 0)
      .sort((a, b) => waits[b] - waits[a])[0] ?? null;
  return { states, held, waits, bottleneck, ...throughput(jobs), ...report };
}

function progressState(jobs, snapshot, limits, previousKey) {
  const {
    states,
    held,
    merged,
    mergedLastHour,
    untrackedMerges,
    pullRequests,
    waits,
    bottleneck,
    retries,
    partial,
  } = dashboard(jobs);
  const budgets = capacity(jobs, snapshot.machines);
  const freeSlots = budgets.reduce((n, m) => n + m.available.slots, 0);
  const machines = budgets
    .map(({ id, implementations, reviews, idleReason, load, available }) => ({
      exhausted: Object.keys(available).filter((k) => available[k] === 0),
      id,
      implementations,
      reviews,
      load,
      idleReason:
        idleReason ??
        (!implementations && !reviews
          ? snapshot.idle?.find((m) => m.id === id)?.reason
          : undefined),
    }))
    .sort((a, b) => a.id.localeCompare(b.id));
  const summary = {
    states,
    held,
    merged,
    mergedLastHour,
    untrackedMerges,
    pullRequests,
    waits,
    bottleneck,
    retries,
    partial,
    freeSlots,
  };
  // Compare milestones, ignoring the clock and routine load fluctuations.
  const key = JSON.stringify({
    ...summary,
    intake: budget(jobs, limits).reasons,
    usage: limits.usage,
    machines: machines.map(({ load, ...activity }) => activity),
  });
  if (previousKey === key) return { result: { changed: false }, key };
  return {
    result: {
      changed: true,
      ...summary,
      machines,
      budget: budget(jobs, limits),
    },
    key,
  };
}

function progress(jobs, snapshot, run, limits) {
  const file = join(run, "last-progress.json");
  const previousKey = existsSync(file) ? readFileSync(file, "utf8") : null;
  const { result, key } = progressState(jobs, snapshot, limits, previousKey);
  if (!result.changed) return result;
  writeFileSync(file + ".new", key);
  renameSync(file + ".new", file);
  return result;
}

function next(jobs, snapshot, limits) {
  const { launch, remaining, refill, idle, freeSlots, needsSample } = plan(
    jobs,
    snapshot,
    limits,
  );
  return {
    launch: launch.map((job) => ({
      key: job.key,
      version: job.version,
      owner: job.owner,
      tier: job.tier,
      profile: job.profile,
      threadId: job.threadId,
      handoff: job.handoff,
      ...(job.pendingRepairs && { repairUrls: job.pendingRepairs }),
      prs: job.prs?.map(({ url, head }) => ({ url, head })),
      note: job.note,
    })),
    remaining,
    refill,
    idle,
    freeSlots,
    needsSample,
  };
}

function findPr(jobs, url) {
  const matches = [];
  for (const job of Object.values(jobs)) {
    if (finished(job)) continue;
    for (const pr of job.prs ?? [])
      if (pr.url === url) matches.push({ job, pr });
  }
  check(matches.length === 1, "Unknown or ambiguous PR");
  return matches[0];
}

function setHold(jobs, command, event) {
  const { key, version, url, head, reason, until, note } = event;
  const job = assignment(jobs, key, version);
  const { job: owner, pr } = findPr(jobs, url);
  check(owner === job && text(head), "Wrong assignment or missing head");
  check(
    ["waiting", "ready", "parked"].includes(job.state),
    "Confirm worker stopped before changing holds",
  );
  if (command === "hold") {
    check(!pr.hold && head === pr.head, "Already held or stale head");
    check(
      text(reason) && text(until),
      "Supply a reason and resumption condition",
    );
  } else {
    check(pr.hold && text(note), "Expected a held PR and resume evidence");
  }
  // Changing scope invalidates a queued wake. Keep the original worker and disk.
  if (job.state === "ready") {
    record(jobs, {
      key,
      version,
      state: "waiting",
      taskId: job.taskId,
      prs: activePrs(job),
      note: reason ?? note,
    });
  } else job.version++;
  delete pr.signals;
  delete job.mergeReady;
  if (command === "hold") pr.hold = { reason, until };
  else {
    delete pr.hold;
    pr.head = head;
    job.note = note;
  }
  return { key, version: job.version, state: job.state, url };
}

// These observations guide scheduling only. A merge always requires fresh evidence.
const verdicts = ["unknown", "pending", "passed", "failed"];
const signals = {
  state: ["unknown", "open", "closed", "merged"],
  ci: verdicts,
  codspeed: [...verdicts, "review"],
  codex: [...verdicts, "not-required", "quota"],
  independent: [...verdicts, "not-required"],
  mergeability: ["unknown", "pending", "clean", "conflict"],
};

function observe(jobs, input) {
  const { key, version, url, head } = input;
  const job = assignment(jobs, key, version);
  check(
    ["waiting", "ready", "parked"].includes(job.state),
    "Expected a waiting or ready assignment or a parked worker",
  );
  const { job: owner, pr } = findPr(jobs, url);
  check(owner === job && text(head), "Wrong assignment or missing head");
  check(!pr.hold, "Cannot observe a held PR");
  const changed = [];
  if (head !== pr.head) {
    pr.head = head;
    delete pr.signals;
    changed.push("head");
  }
  const values = pr.signals ?? {};
  for (const [name, options] of Object.entries(signals)) {
    if (!Object.hasOwn(input, name)) continue;
    check(options.includes(input[name]), "Invalid PR " + name);
    if (values[name] === input[name]) continue;
    values[name] = input[name];
    changed.push(name);
  }
  if (input.unresolved !== undefined) {
    const ids = input.unresolved;
    check(
      ids === null || (Array.isArray(ids) && ids.every(text)),
      "Expected unresolved thread IDs or null",
    );
    const sorted = ids === null ? null : [...new Set(ids)].sort();
    if (JSON.stringify(sorted) !== JSON.stringify(values.unresolved)) {
      values.unresolved = sorted;
      changed.push("unresolved");
    }
  }
  if (changed.length) {
    if (Object.keys(values).length) pr.signals = values;
    delete job.mergeReady;
    if (job.pendingRepairs) {
      record(jobs, {
        key,
        version,
        taskId: job.taskId,
        state: "waiting",
        prs: activePrs(job),
        note: job.note,
      });
    } else job.version++;
  }
  return { key, version: job.version, changed };
}

function sameHeads(current, reported) {
  if (!Array.isArray(reported) || current.length !== reported.length)
    return false;
  const heads = new Map(reported.map(({ url, head }) => [url, head]));
  return (
    heads.size === current.length &&
    current.every((pr) => heads.get(pr.url) === pr.head)
  );
}

function applyEvent(jobs, command, event) {
  const { key, version, result } = event;
  const job = assignment(jobs, key, version);
  if (command === "wake") {
    check(
      job.state === "waiting" || job.state === "parked",
      "Expected a waiting or parked worker",
    );
    check(
      event.taskId === undefined || event.taskId === job.taskId,
      "Wrong task",
    );
    if (job.prs && !job.prs.some((pr) => pr.hold))
      check(sameHeads(job.prs, event.prs), "Supply all current PR heads");
    record(jobs, { ...event, state: "ready", taskId: job.taskId });
  } else {
    check(text(result?.taskId), "Missing T3 task ID");
    if (result.remoteChild)
      check(
        result.remoteChild.environmentId === job.owner,
        "Wrong worker environment",
      );
    const threadId =
      result.remoteChild?.threadId ?? result.childThreadId ?? result.threadId;
    if (command === "ack") {
      check(job.state === "launching", "Expected a launch");
      check(
        !Object.values(jobs).some(
          (other) => other !== job && other.taskId === result.taskId,
        ),
        "Task already assigned",
      );
      record(jobs, {
        key,
        version,
        state: "running",
        taskId: result.taskId,
        threadId,
      });
    } else {
      check(job.state === "running", "Expected a running worker");
      check(!threadId || threadId === job.threadId, "Wrong worker thread");
      check(
        result.status === "completed" &&
          result.workState === "result_available" &&
          result.hasPendingChildRuns === false &&
          result.hasPendingQuestion === false &&
          result.pendingApproval === null,
        "Expected a completed task without pending work",
      );
      record(jobs, { ...event, taskId: result.taskId });
    }
  }
  return { key, version: job.version, state: job.state };
}

function read(file) {
  return JSON.parse(readFileSync(file, "utf8"));
}

function prStatus(jobs, url) {
  const { job, pr } = findPr(jobs, url);
  return {
    key: job.key,
    version: job.version,
    assignment: job.state,
    ...(job.repairs?.[pr.url] && { repairRounds: job.repairs[pr.url] }),
    url: pr.url,
    head: pr.head,
    hold: pr.hold,
    ...pr.signals,
  };
}

function activeJobs(jobs) {
  return Object.values(jobs)
    .filter((job) => !finished(job))
    .map((job) => ({
      key: job.key,
      version: job.version,
      state: job.state,
      owner: job.owner,
      tier: job.tier,
      profile: job.profile,
      ...(job.taskId && { taskId: job.taskId }),
      ...(job.threadId && { threadId: job.threadId }),
      ...(job.prs?.length && {
        prs: job.prs.map((pr) => ({
          url: pr.url,
          head: pr.head,
          ...(pr.hold && { hold: pr.hold }),
          ...(job.repairs?.[pr.url] && { repairRounds: job.repairs[pr.url] }),
        })),
      }),
      ...(job.note && { note: job.note }),
    }));
}

function runBatch(jobs, limits, steps, run) {
  check(
    Array.isArray(steps) && steps.length > 0,
    "Expected a nonempty batch of operations",
  );
  const progressFile = join(run, "last-progress.json");
  const initialProgressKey = existsSync(progressFile)
    ? readFileSync(progressFile, "utf8")
    : null;
  let progressKey = initialProgressKey;
  let jobsChanged = false;
  const versions = new Map();
  const resolveVersion = (payload) => {
    if (payload.version !== "prev") return payload;
    check(
      text(payload.key) && versions.has(payload.key),
      "No prior version in batch for key",
    );
    return { ...payload, version: versions.get(payload.key) };
  };
  const loadSnapshot = (snapshot) => {
    check(
      typeof snapshot === "string"
        ? text(snapshot)
        : snapshot && typeof snapshot === "object" && !Array.isArray(snapshot),
      "Expected snapshot path or object",
    );
    return typeof snapshot === "string" ? read(snapshot) : snapshot;
  };
  const results = [];
  for (const step of steps) {
    check(
      step && typeof step === "object" && !Array.isArray(step) && text(step.op),
      "Expected batch step with op",
    );
    const { op, ...rest } = step;
    if (limits.stopped)
      check(!["plan", "next", "wake", "resume"].includes(op), "Run stopped");
    if (op === "pr") {
      if (Array.isArray(rest.urls)) {
        check(rest.urls.length > 0, "Expected PR URLs");
        results.push(rest.urls.map((url) => prStatus(jobs, url)));
      } else {
        check(text(rest.url), "Expected PR URL");
        results.push(prStatus(jobs, rest.url));
      }
    } else if (op === "active") {
      results.push(activeJobs(jobs));
    } else if (op === "budget") {
      results.push(budget(jobs, limits));
    } else if (op === "dashboard") {
      results.push(dashboard(jobs));
    } else if (op === "capacity") {
      results.push(capacity(jobs, loadSnapshot(rest.snapshot).machines));
    } else if (op === "intake") {
      const snap = loadSnapshot(rest.snapshot);
      results.push(issueIntake(jobs, snap, limits, capacity(jobs, snap.machines)));
    } else if (op === "report") {
      const nextProgress = progressState(
        jobs,
        loadSnapshot(rest.snapshot),
        limits,
        progressKey,
      );
      if (nextProgress.result.changed) progressKey = nextProgress.key;
      results.push(nextProgress.result);
    } else if (op === "plan" || op === "next") {
      const snap = loadSnapshot(rest.snapshot);
      const res =
        op === "plan" ? plan(jobs, snap, limits) : next(jobs, snap, limits);
      for (const entry of res.launch) versions.set(entry.key, entry.version);
      jobsChanged = true;
      results.push(res);
    } else if (op === "record") {
      const res = record(jobs, resolveVersion(rest));
      versions.set(res.key, res.version);
      jobsChanged = true;
      results.push(res);
    } else if (op === "observe") {
      const res = observe(jobs, resolveVersion(rest));
      versions.set(res.key, res.version);
      jobsChanged = true;
      results.push(res);
    } else if (op === "hold" || op === "resume") {
      const res = setHold(jobs, op, resolveVersion(rest));
      versions.set(res.key, res.version);
      jobsChanged = true;
      results.push(res);
    } else if (op === "ack" || op === "complete" || op === "wake") {
      const res = applyEvent(jobs, op, resolveVersion(rest));
      versions.set(res.key, res.version);
      jobsChanged = true;
      results.push(res);
    } else {
      check(false, "Unsupported batch op: " + op);
    }
  }
  return { results, jobsChanged, progressFile, initialProgressKey, progressKey };
}

// Keep the coordinator's next action visible even when it saves or filters
// stdout. Only the last relevant step of a committed batch still applies.
function notifyRefill(results) {
  const latest = results.findLast(
    (r) =>
      Object.hasOwn(r, "refill") ||
      ["waiting", "parked", "released", "done"].includes(r.state),
  );
  const stale = latest?.needsSample ?? [];
  if (stale.length && latest?.refill) {
    console.error(
      `Refresh stale machine probes (${stale.join(", ")}) and refill before yielding. Reuse spare summaries or fetch up to ${latest.refill.limit} more for up to ${latest.refill.newIssues} new issues, then run next within the remaining limits.`,
    );
  } else if (stale.length) {
    console.error(
      `Refresh stale machine probes (${stale.join(", ")}) before yielding, then recheck capacity and run next.`,
    );
  } else if (latest?.refill) {
    console.error(
      `Refill before yielding. Reuse spare summaries or fetch up to ${latest.refill.limit} more for up to ${latest.refill.newIssues} new issues, then run next within the remaining limits.`,
    );
  } else if (latest && !Object.hasOwn(latest, "refill")) {
    console.error(
      "Recheck capacity and run next before yielding, even with an empty shortlist.",
    );
  }
}

export async function main(args, notify) {
  const [command, run, input, machineId, probeInput] = args;
  if (command === "probe" && args.length === 1) return probe();
  if (command === "start" && args.length === 1) {
    const dir = mkdtempSync(join(tmpdir(), "fix-many-issues-"));
    writeFileSync(join(dir, "jobs.json"), "{}");
    return dir;
  }
  const usage =
    "Expected probe, start, (status|active|stats|dashboard|budget|stop) RUN or pr RUN URL... or sample RUN SNAPSHOT MACHINE [PROBE] or (limits|intake|capacity|report|plan|next|record|ack|complete|wake|observe|hold|resume|batch) RUN INPUT";
  check(run, usage);
  const file = join(run, "jobs.json");
  const controls = join(run, "limits.json");
  const loadLimits = () => (existsSync(controls) ? read(controls) : {});
  if (command === "budget" && args.length === 2)
    return budget(read(file), loadLimits());
  if (command === "stats" && args.length === 2) return stats(read(file));
  if (command === "dashboard" && args.length === 2)
    return dashboard(read(file));
  if (command === "active" && args.length === 2)
    return activeJobs(read(file));
  if (command === "status" && args.length === 2) return read(file);
  if (command === "intake" && args.length === 3) {
    const jobs = read(file);
    const snapshot = read(input === "-" ? 0 : input);
    return issueIntake(
      jobs,
      snapshot,
      loadLimits(),
      capacity(jobs, snapshot.machines),
    );
  }
  if (command === "capacity" && args.length === 3)
    return capacity(read(file), read(input === "-" ? 0 : input).machines);
  if (command === "sample" && (args.length === 4 || args.length === 5)) {
    const snapshot = read(input);
    await refreshSamples(snapshot.machines, machineId, probeInput);
    const jobs = read(file);
    const budgets = capacity(jobs, snapshot.machines);
    const intake = issueIntake(jobs, snapshot, loadLimits(), budgets);
    // Write only after every check passed, so a bad reading changes nothing.
    writeFileSync(input + ".new", JSON.stringify(snapshot));
    renameSync(input + ".new", input);
    return { machine: budgets.find((m) => m.id === machineId), intake };
  }
  if (command === "pr" && args.length >= 3) {
    const jobs = read(file);
    return args.length === 3
      ? prStatus(jobs, input)
      : args.slice(2).map((url) => prStatus(jobs, url));
  }
  check(
    ([
      "limits",
      "record",
      "report",
      "plan",
      "next",
      "ack",
      "complete",
      "wake",
      "observe",
      "hold",
      "resume",
      "batch",
    ].includes(command) &&
      args.length === 3) ||
      (command === "stop" && args.length === 2),
    usage,
  );
  const lock = join(run, "writing");
  mkdirSync(lock);
  try {
    const jobs = read(file);
    const limits = loadLimits();
    if (command === "stop" || command === "limits") {
      const updated =
        command === "stop"
          ? { ...limits, stopped: true }
          : updateLimits(limits, read(input === "-" ? 0 : input));
      writeFileSync(controls + ".new", JSON.stringify(updated));
      renameSync(controls + ".new", controls);
      return budget(jobs, updated);
    }
    if (limits.stopped)
      check(
        !["plan", "next", "wake", "resume"].includes(command),
        "Run stopped",
      );
    const data = read(input === "-" ? 0 : input);
    if (command === "batch") {
      const {
        results,
        jobsChanged,
        progressFile,
        initialProgressKey,
        progressKey,
      } = runBatch(jobs, limits, data, run);
      if (jobsChanged) {
        writeFileSync(file + ".new", JSON.stringify(jobs));
        renameSync(file + ".new", file);
      }
      if (progressKey !== initialProgressKey) {
        writeFileSync(progressFile + ".new", progressKey);
        renameSync(progressFile + ".new", progressFile);
      }
      if (!limits.stopped) notify?.(results);
      return results;
    }
    if (command === "report") return progress(jobs, data, run, limits);
    let result;
    if (command === "plan") result = plan(jobs, data, limits);
    else if (command === "next") result = next(jobs, data, limits);
    else if (command === "record") result = record(jobs, data);
    else if (command === "observe") result = observe(jobs, data);
    else if (command === "hold" || command === "resume")
      result = setHold(jobs, command, data);
    else result = applyEvent(jobs, command, data);
    writeFileSync(file + ".new", JSON.stringify(jobs));
    renameSync(file + ".new", file);
    if (!limits.stopped) notify?.([result]);
    return result;
  } finally {
    rmdirSync(lock);
  }
}

if (isWorkspaceCli(import.meta)) {
  try {
    const result = await main(process.argv.slice(2), notifyRefill);
    console.log(typeof result === "string" ? result : JSON.stringify(result));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
