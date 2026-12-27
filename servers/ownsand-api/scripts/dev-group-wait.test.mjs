// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import test from "node:test";

import { waitForGroupGone } from "../../internal/devlauncher/group.mjs";

// The accounts-api and ownsand-api launchers share this wait.
// These tests drive waitForGroupGone with a fake monotonic clock, sleep and
// group probe, so they spawn nothing, run on every platform and do not depend
// on the host clock. The grace period is 5000 ms and the poll interval 50 ms.
const GraceMs = 5000;
const PollMs = 50;

// A fake clock whose `sleep` advances it by the requested time.
function fakeClock() {
  const clock = {
    time: 1000,
    sleeps: [],
    now: () => clock.time,
    sleep: async (ms) => {
      clock.sleeps.push(ms);
      clock.time += ms;
    },
  };
  return clock;
}

const esrch = () =>
  Object.assign(new Error("no such process"), { code: "ESRCH" });

// A live member keeps the group, so the group check decides on Linux too.
const liveGroup = {
  platform: "linux",
  listProcesses: () => "9000 4321 S\n",
};

test("waitForGroupGone returns at once when the group is already empty", async () => {
  const clock = fakeClock();
  const probed = [];
  await waitForGroupGone(4321, {
    ...clock,
    ...liveGroup,
    kill: (pid, signal) => {
      probed.push([pid, signal]);
      throw esrch();
    },
  });
  assert.deepEqual(probed, [[-4321, 0]]);
  assert.deepEqual(clock.sleeps, []);
});

test("waitForGroupGone polls until the group disappears", async () => {
  const clock = fakeClock();
  let probes = 0;
  await waitForGroupGone(4321, {
    ...clock,
    ...liveGroup,
    kill: () => {
      probes += 1;
      if (probes === 4) throw esrch();
    },
  });
  assert.equal(probes, 4);
  assert.deepEqual(clock.sleeps, [PollMs, PollMs, PollMs]);
});

test("waitForGroupGone gives up after the grace period when the group stays", async () => {
  const clock = fakeClock();
  let probes = 0;
  await waitForGroupGone(4321, {
    ...clock,
    ...liveGroup,
    kill: () => {
      probes += 1;
    },
  });
  assert.equal(probes, GraceMs / PollMs);
  assert.equal(clock.time, 1000 + GraceMs);
});

test("waitForGroupGone keeps polling after another error code", async () => {
  const clock = fakeClock();
  let probes = 0;
  await waitForGroupGone(4321, {
    ...clock,
    ...liveGroup,
    kill: () => {
      probes += 1;
      if (probes < 3)
        throw Object.assign(new Error("denied"), { code: "EPERM" });
      throw esrch();
    },
  });
  assert.equal(probes, 3);
});

// These cases do not inject `now`, so the wait reads its default clock. The test
// simulates both host clocks: `sleep` advances them together, and only the wall
// clock steps by an hour on the first probe. A forward step would cut a
// wall-clock deadline short, and a backward step would extend it.
for (const [direction, stepMs] of [
  ["forward", 3_600_000],
  ["backward", -3_600_000],
]) {
  test(`waitForGroupGone ignores a ${direction} wall-clock jump`, async (t) => {
    const clock = fakeClock();
    const startMs = clock.time;
    let wallStepMs = 0;
    t.mock.method(performance, "now", () => clock.time);
    t.mock.method(Date, "now", () => clock.time + wallStepMs);
    let probes = 0;
    await waitForGroupGone(4321, {
      sleep: clock.sleep,
      ...liveGroup,
      kill: () => {
        probes += 1;
        wallStepMs = stepMs;
      },
    });
    assert.equal(probes, GraceMs / PollMs);
    assert.equal(clock.time, startMs + GraceMs);
  });
}

// Linux build group wait with a process table. The tests drive
// `waitForGroupGone` with a simulated clock, group probe and process table, so
// they spawn nothing and run on every platform.
const ProbeGroupId = 4321;
const ProbeGroupPollMs = 50;
const ProbeGroupGraceMs = 5000;
const ProbeTimeoutMs = 500;
const processRows = (...rows) =>
  `${rows.map(([pid, group, state]) => `${pid} ${group} ${state}`).join("\n")}\n`;

function simulatedProcessTable({ rowsAt, groupGoneAfterMs = Infinity }) {
  let timeMs = 1_000;
  const startMs = timeMs;
  const sim = {
    probes: 0,
    inspections: [],
    sleeps: [],
    elapsedMs: () => timeMs - startMs,
    options: {
      platform: "linux",
      now: () => timeMs,
      sleep: async (ms) => {
        sim.sleeps.push(ms);
        timeMs += ms;
      },
      kill: () => {
        sim.probes += 1;
        if (timeMs - startMs >= groupGoneAfterMs) throw esrch();
      },
      listProcesses: (budgetMs) => {
        sim.inspections.push(budgetMs);
        return rowsAt(timeMs - startMs);
      },
    },
  };
  return sim;
}

test("the group wait continues while a live member remains and ends at the first poll that finds only zombies", async () => {
  const sim = simulatedProcessTable({
    rowsAt: (elapsedMs) =>
      elapsedMs < 200
        ? processRows(
            [900, 100, "S"],
            [901, ProbeGroupId, "Z"],
            [902, ProbeGroupId, "S"],
          )
        : processRows([900, 100, "S"], [901, ProbeGroupId, "Z"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  // The live member leaves at 200 ms; the wait ends at that poll.
  assert.equal(sim.elapsedMs(), 200);
  assert.equal(sim.sleeps.length, 200 / ProbeGroupPollMs);
  assert.equal(sim.inspections.length, 200 / ProbeGroupPollMs + 1);
});

test("the group wait ends at the first poll when the group has only zombies", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () =>
      processRows([901, ProbeGroupId, "Z"], [902, ProbeGroupId, "Z+"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), 0);
  assert.deepEqual(sim.sleeps, []);
  assert.equal(sim.probes, 1);
});

test("the group wait ignores live processes of other groups and the group leader's zombie", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () =>
      processRows(
        [1, 1, "Ss"],
        [900, 100, "S"],
        [4321, ProbeGroupId, "Z"],
        [43210, 43210, "S"],
      ),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), 0);
});

test("the group wait stays bounded by the grace period while a live member remains", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () => processRows([902, ProbeGroupId, "S"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), ProbeGroupGraceMs);
  assert.equal(sim.probes, ProbeGroupGraceMs / ProbeGroupPollMs);
});

test("the group wait falls back to the group check when the process table is unavailable", async () => {
  for (const failure of [
    () => {
      throw Object.assign(new Error("spawn ps ENOENT"), { code: "ENOENT" });
    },
    () => {
      throw Object.assign(new Error("spawnSync ps ETIMEDOUT"), {
        code: "ETIMEDOUT",
      });
    },
  ]) {
    // The group stays: the wait lasts the whole grace period.
    const stays = simulatedProcessTable({ rowsAt: failure });
    await waitForGroupGone(ProbeGroupId, stays.options);
    assert.equal(stays.elapsedMs(), ProbeGroupGraceMs);
    assert.equal(stays.probes, ProbeGroupGraceMs / ProbeGroupPollMs);
    // The group ends: the group check ends the wait, as without the table.
    const ends = simulatedProcessTable({
      rowsAt: failure,
      groupGoneAfterMs: 300,
    });
    await waitForGroupGone(ProbeGroupId, ends.options);
    assert.equal(ends.elapsedMs(), 300);
  }
});

test("the group wait never reads the process table of a group that is gone or off Linux", async () => {
  const gone = simulatedProcessTable({
    rowsAt: () => assert.fail("the table of a gone group was read"),
    groupGoneAfterMs: 0,
  });
  await waitForGroupGone(ProbeGroupId, gone.options);
  assert.deepEqual(gone.inspections, []);

  for (const platform of ["darwin", "win32", "freebsd"]) {
    const other = simulatedProcessTable({
      rowsAt: () => assert.fail(`the table was read on ${platform}`),
    });
    await waitForGroupGone(ProbeGroupId, { ...other.options, platform });
    assert.equal(other.elapsedMs(), ProbeGroupGraceMs);
    assert.deepEqual(other.inspections, []);
  }
});

test("the group wait gives each inspection only the time left before its deadline", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () => processRows([902, ProbeGroupId, "S"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.ok(sim.inspections.length > 0);
  assert.ok(sim.inspections.every((ms) => ms >= 1 && ms <= ProbeTimeoutMs));
  const last = sim.inspections.at(-1);
  assert.equal(last, ProbeGroupPollMs);
});

test("the group wait requests no delay past its deadline after a slow inspection", async () => {
  for (const [leftMs, failure] of [
    [0, null],
    [
      0,
      Object.assign(new Error("spawnSync ps ETIMEDOUT"), { code: "ETIMEDOUT" }),
    ],
    [20, null],
  ]) {
    let timeMs = 1_000;
    const sleeps = [];
    await waitForGroupGone(ProbeGroupId, {
      platform: "linux",
      now: () => timeMs,
      sleep: async (ms) => {
        sleeps.push(ms);
        timeMs += ms;
      },
      kill: () => {},
      // Each inspection takes its whole budget. The final one, whose budget is
      // the time left, leaves `leftMs` of the grace period.
      listProcesses: (budgetMs) => {
        timeMs += budgetMs < ProbeTimeoutMs ? budgetMs - leftMs : budgetMs;
        if (failure) throw failure;
        return processRows([902, ProbeGroupId, "S"]);
      },
    });
    assert.deepEqual(sleeps, [
      ...Array(9).fill(ProbeGroupPollMs),
      ...(leftMs ? [leftMs] : []),
    ]);
    assert.equal(timeMs, 1_000 + ProbeGroupGraceMs);
  }
});

// Process groups exist on POSIX only; the launcher starts no supervisor on Windows.
test(
  "waitForGroupGone uses the real clock and probe by default",
  { skip: process.platform === "win32" },
  async () => {
    // Group id 0x7ffffffe is not in use, so the probe fails with ESRCH at once.
    const started = performance.now();
    await waitForGroupGone(0x7ffffffe);
    assert.ok(performance.now() - started < 1000);
  },
);
