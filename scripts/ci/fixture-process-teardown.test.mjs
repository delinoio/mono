// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";

import { killForeignDescendants } from "./fixture-process.mjs";

const Owner = 100;
const row = (ppid, pgid, started = "first") => ({ ppid, pgid, started });
// The owner, its command, and a `timeout` child that leads its own group.
const fixtureTable = () =>
  new Map([
    [Owner, row(1, Owner)],
    [101, row(Owner, Owner)],
    [102, row(101, 102)],
    [103, row(102, 102)],
  ]);

// Runs the teardown with `listed` as the first process table and `later` as
// every following one, and returns the signaled targets.
function teardown(later, listed = fixtureTable()) {
  let listings = 0;
  const signals = [];
  killForeignDescendants({
    root: Owner,
    list: () => (listings++ === 0 ? listed : later),
    kill: (target, signal) => {
      assert.equal(signal, "SIGKILL");
      signals.push(target);
    },
  });
  return signals;
}

test("teardown signals the descendants that the fixture still owns", () => {
  // A descendant whose parent exited is reparented and stays owned.
  const later = fixtureTable().set(103, row(1, 102));
  assert.deepEqual(teardown(later), [-102, 101, 102, 103]);
});

test("teardown signals no process or group whose number was reassigned", () => {
  const later = fixtureTable()
    .set(102, row(1, 102, "second"))
    .set(103, row(1, 102, "second"));
  assert.deepEqual(teardown(later), [101]);
});

test("teardown signals no group that its descendants left", () => {
  const later = fixtureTable().set(102, row(101, Owner));
  later.delete(103);
  assert.deepEqual(teardown(later), [101, 102]);
});

test("teardown signals nothing without a later process table", () => {
  assert.deepEqual(teardown(undefined), []);
});
