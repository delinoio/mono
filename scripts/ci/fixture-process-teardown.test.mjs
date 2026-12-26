// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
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
