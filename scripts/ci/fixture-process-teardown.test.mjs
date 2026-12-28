// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";

import {
  killForeignDescendants,
  startProcessGroup,
} from "./fixture-process.mjs";

const Owner = 100;
const entry = (ppid, pgid, started = "first") => ({ ppid, pgid, started });
// The owner, its command, and a `timeout` child that leads its own group.
const fixtureProcesses = () =>
  new Map([
    [Owner, entry(1, Owner)],
    [101, entry(Owner, Owner)],
    [102, entry(101, 102)],
    [103, entry(102, 102)],
  ]);

// Runs the teardown with the listing of the running fixture, then shows it
// `later` for every check, and returns the signaled targets.
function teardown(later) {
  const signals = [];
  killForeignDescendants({
    root: Owner,
    table: { list: fixtureProcesses, read: (pid) => later.get(pid) },
    kill: (target, signal) => {
      assert.equal(signal, "SIGKILL");
      signals.push(target);
    },
  });
  return signals;
}

test("teardown signals the descendants that the fixture still owns", () => {
  // A descendant whose parent exited is reparented and stays owned.
  const later = fixtureProcesses().set(103, entry(1, 102));
  assert.deepEqual(teardown(later), [-102, 101, 102, 103]);
});

test("teardown signals no process or group whose number was reassigned", () => {
  const later = fixtureProcesses()
    .set(102, entry(1, 102, "second"))
    .set(103, entry(1, 102, "second"));
  assert.deepEqual(teardown(later), [101]);
});

test("teardown signals no group that its descendants left", () => {
  const later = fixtureProcesses().set(102, entry(101, Owner));
  later.delete(103);
  assert.deepEqual(teardown(later), [101, 102]);
});

test("teardown signals nothing that exited after the listing", () => {
  assert.deepEqual(teardown(new Map()), []);
});

// Runs the teardown on a listing in which the descendant 201 left the owner's
// tree: its parent exited, so init (1) adopted it. `holders` is the table's
// answer for the captured streams.
const Streams = ["pipe:[1]", "pipe:[2]"];
function teardownWithHolders(holders, later) {
  const listed = fixtureProcesses()
    // The caller of the fixture, which holds the other end of the streams.
    .set(50, entry(1, 50))
    .set(Owner, entry(50, Owner))
    .set(201, entry(1, 201))
    .set(202, entry(201, 201));
  const signals = [];
  killForeignDescendants({
    root: Owner,
    streams: Streams,
    table: {
      list: () => listed,
      read: (pid) => (later ?? listed).get(pid),
      holders: (streams) => {
        assert.deepEqual(streams, Streams);
        return holders;
      },
    },
    kill: (target, signal) => {
      assert.equal(signal, "SIGKILL");
      signals.push(target);
    },
  });
  return signals;
}

test("teardown signals a reparented holder of a captured stream", () => {
  const signals = teardownWithHolders([201]);
  // The groups go first. The holder's child is a descendant of the holder.
  assert.deepEqual(signals, [-201, -102, 101, 201, 202, 102, 103]);
});

test("teardown ignores the caller that holds the other stream end", () => {
  // The caller leads the group 50 and must never be signaled with its group.
  const signals = teardownWithHolders([50, Owner]);
  assert.deepEqual(signals, [-102, 101, 102, 103]);
});

test("teardown signals no holder whose number was reassigned", () => {
  const later = fixtureProcesses().set(201, entry(1, 201, "second"));
  assert.deepEqual(teardownWithHolders([201], later), [-102, 101, 102, 103]);
});

test("teardown ignores a holder that the listing does not show", () => {
  const signals = teardownWithHolders([999]);
  assert.deepEqual(signals, [-102, 101, 102, 103]);
});

test("teardown still works when the holders cannot be listed", () => {
  const listed = fixtureProcesses();
  const signals = [];
  killForeignDescendants({
    root: Owner,
    streams: Streams,
    table: {
      list: () => listed,
      read: (pid) => listed.get(pid),
      holders: () => {
        throw new Error("no /proc");
      },
    },
    kill: (target) => signals.push(target),
  });
  assert.deepEqual(signals, [-102, 101, 102, 103]);
});

test(
  "reap stops a descendant that left the owner group",
  {
    skip: process.platform === "win32" && "process groups need POSIX",
    timeout: 20_000,
  },
  async (t) => {
    // The descendant leads its own group and holds the captured pipes, so the
    // reap finishes only when the teardown stops it.
    const { child, reap } = startProcessGroup(process.execPath, [
      "-e",
      `const { pid } = require("node:child_process").spawn("sleep", ["30"], {
        detached: true,
        stdio: "inherit",
      });
      console.log(pid);
      setInterval(() => {}, 1_000);`,
    ]);
    let pid;
    t.after(() => {
      // Stop the descendant when the teardown did not.
      try {
        if (pid !== undefined) process.kill(pid, "SIGKILL");
      } catch {
        // The teardown stopped it.
      }
    });
    pid = Number(
      await new Promise((resolve) => child.stdout.once("data", resolve)),
    );
    const { stdout } = await reap();
    assert.equal(Number(stdout), pid);
  },
);

// A zombie has exited and holds nothing.
function isRunning(pid) {
  try {
    return !readFileSync(`/proc/${pid}/stat`, "utf8").includes(") Z ");
  } catch {
    return false;
  }
}

// Waits until the command reported its exit. A reap before that kills the
// command and reports no status.
async function commandExited(child) {
  while (child.exitCode === null && child.signalCode === null)
    await new Promise((resolve) => setTimeout(resolve, 10));
}

const linuxOnly = {
  skip: process.platform !== "linux" && "stream holders need /proc",
  timeout: 20_000,
};

test(
  "reap stops a reparented descendant that holds the captured streams",
  linuxOnly,
  async (t) => {
    // The shell exits at once, so init or a subreaper adopts `setsid sleep`,
    // which leaves the owner group and the parent links of the owner.
    const { child, reap } = startProcessGroup("sh", [
      "-c",
      "setsid sleep 30 & echo $!; exit 0",
    ]);
    let pid;
    t.after(() => {
      // Stop the descendant when the teardown did not.
      if (pid !== undefined && isRunning(pid)) process.kill(pid, "SIGKILL");
    });
    pid = Number(
      await new Promise((resolve) => child.stdout.once("data", resolve)),
    );
    await commandExited(child);
    const started = Date.now();
    const { status } = await reap();
    assert.equal(status, 0);
    assert.ok(Date.now() - started < 5_000, "the reap waited for the sleep");
    for (let tries = 0; isRunning(pid) && tries < 100; tries += 1)
      await new Promise((resolve) => setTimeout(resolve, 20));
    assert.equal(isRunning(pid), false, "the descendant is still running");
  },
);

test(
  "reap leaves a process that holds no captured stream running",
  linuxOnly,
  async (t) => {
    // An unrelated process of the caller must survive, also when it runs in
    // its own group beside a reparented descendant of the fixture.
    const unrelated = spawn("sleep", ["30"], {
      detached: true,
      stdio: "ignore",
    });
    t.after(() => unrelated.kill("SIGKILL"));
    const { child, reap } = startProcessGroup("sh", [
      "-c",
      "setsid sleep 30 & echo $!; exit 0",
    ]);
    const pid = Number(
      await new Promise((resolve) => child.stdout.once("data", resolve)),
    );
    t.after(() => {
      if (isRunning(pid)) process.kill(pid, "SIGKILL");
    });
    await commandExited(child);
    await reap();
    assert.equal(isRunning(unrelated.pid), true);
    assert.equal(isRunning(process.pid), true);
  },
);
