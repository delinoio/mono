// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { deadlineSkipReason } from "./fixture-deadline.mjs";

// The probe reads Linux /proc/uptime, and the fake commands are POSIX shell
// scripts.
const skip =
  process.platform !== "linux" && "deadline fixtures need Linux /proc/uptime";

function fakeTimeout(t, body) {
  const dir = mkdtempSync(join(tmpdir(), "fixture-deadline-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const path = join(dir, "timeout");
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
  return path;
}

test("does not skip for GNU coreutils timeout", { skip }, (t) => {
  const timeoutCommand = fakeTimeout(
    t,
    "echo 'timeout (GNU coreutils) 9.4'; exit 0",
  );
  assert.equal(deadlineSkipReason({ timeoutCommand }), false);
});

test("skips for a timeout that is not GNU coreutils", { skip }, (t) => {
  const timeoutCommand = fakeTimeout(t, "echo 'BSD timeout'; exit 0");
  assert.equal(
    deadlineSkipReason({ timeoutCommand }),
    "GNU coreutils timeout is not available",
  );
});

test("skips when timeout is not installed", { skip }, () => {
  assert.equal(
    deadlineSkipReason({ timeoutCommand: "timeout-that-does-not-exist" }),
    "GNU coreutils timeout is not available",
  );
});

test("does not probe timeout when only uptime is needed", { skip }, () => {
  assert.equal(
    deadlineSkipReason({
      needsTimeout: false,
      timeoutCommand: "timeout-that-does-not-exist",
    }),
    false,
  );
});

test("skips with a readable reason when timeout stalls", { skip }, (t) => {
  // `exec` replaces the shell, so killing the process also ends the sleep.
  const timeoutCommand = fakeTimeout(t, "exec sleep 30");
  const started = Date.now();
  const reason = deadlineSkipReason({ timeoutCommand, probeTimeoutMs: 200 });
  assert.equal(
    reason,
    `${timeoutCommand} --version did not answer within 0.2s`,
  );
  assert.ok(
    Date.now() - started < 10_000,
    "the stalled probe must return near its deadline",
  );
});
