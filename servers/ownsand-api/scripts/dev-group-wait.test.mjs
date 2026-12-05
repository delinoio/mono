// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import test from "node:test";

import { waitForGroupGone } from "./dev.mjs";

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

test("waitForGroupGone returns at once when the group is already empty", async () => {
  const clock = fakeClock();
  const probed = [];
  await waitForGroupGone(4321, {
    ...clock,
    kill: (id) => {
      probed.push(id);
      throw esrch();
    },
  });
  assert.deepEqual(probed, [-4321]);
  assert.deepEqual(clock.sleeps, []);
});

test("waitForGroupGone polls until the group disappears", async () => {
  const clock = fakeClock();
  let probes = 0;
  await waitForGroupGone(4321, {
    ...clock,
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
    kill: () => {
      probes += 1;
      if (probes < 3)
        throw Object.assign(new Error("denied"), { code: "EPERM" });
      throw esrch();
    },
  });
  assert.equal(probes, 3);
});

test("waitForGroupGone ignores a forward wall-clock jump", async () => {
  const clock = fakeClock();
  const realNow = Date.now;
  let probes = 0;
  // A wall clock that jumps forward by an hour on the first probe. The wait
  // reads only the injected monotonic clock, so it must still run the whole
  // grace period.
  Date.now = () => realNow() + 3_600_000;
  try {
    await waitForGroupGone(4321, {
      ...clock,
      kill: () => {
        probes += 1;
      },
    });
  } finally {
    Date.now = realNow;
  }
  assert.equal(probes, GraceMs / PollMs);
});

test("waitForGroupGone ignores a backward wall-clock jump", async () => {
  const clock = fakeClock();
  const realNow = Date.now;
  let probes = 0;
  // A wall clock that steps back by an hour would extend a Date.now deadline.
  Date.now = () => realNow() - 3_600_000;
  try {
    await waitForGroupGone(4321, {
      ...clock,
      kill: () => {
        probes += 1;
      },
    });
  } finally {
    Date.now = realNow;
  }
  assert.equal(probes, GraceMs / PollMs);
  assert.equal(clock.time, 1000 + GraceMs);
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
