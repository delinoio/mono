// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";

import { startProcessGroup } from "./fixture-process.mjs";

const posixOnly = {
  skip: process.platform === "win32" && "process groups need POSIX",
};

// Starts a fixture whose owner runs `hook` first. The owner inherits
// NODE_OPTIONS when the fixture forks it, which happens synchronously.
function startWithOwnerHook(hook, command, args) {
  const nodeOptions = process.env.NODE_OPTIONS;
  const env = { ...process.env };
  process.env.NODE_OPTIONS = `--import=data:text/javascript,${encodeURIComponent(hook)}`;
  try {
    // The command gets the environment without the hook.
    return startProcessGroup(command, args, { env });
  } finally {
    if (nodeOptions === undefined) delete process.env.NODE_OPTIONS;
    else process.env.NODE_OPTIONS = nodeOptions;
  }
}

// A zombie has exited and holds nothing.
function isRunning(pid) {
  try {
    const state = execFileSync("ps", ["-o", "stat=", "-p", String(pid)], {
      encoding: "utf8",
    });
    return !state.trim().startsWith("Z");
  } catch {
    return false;
  }
}

test(
  "owner loss before the start report leaves no running command",
  posixOnly,
  async (t) => {
    const root = mkdtempSync(join(tmpdir(), "fixture-orphan-"));
    const pidFile = join(root, "command.pid");
    let pid;
    t.after(() => {
      if (pid !== undefined && isRunning(pid)) process.kill(pid, "SIGKILL");
      rmSync(root, { recursive: true, force: true });
    });
    // Record the command PID and end the owner in place of the start report.
    const run = startWithOwnerHook(
      `import { writeFileSync } from "node:fs";
      const send = process.send.bind(process);
      process.send = (message, ...rest) => {
        if (message.type !== "started") return send(message, ...rest);
        writeFileSync(${JSON.stringify(pidFile)}, String(message.pid));
        process.kill(process.pid, "SIGKILL");
      };`,
      "sleep",
      ["30"],
    );
    run.child.stdin.end();

    await assert.rejects(run.done, /Fixture process owner/);
    await assert.rejects(run.reap(), /Fixture process owner/);
    assert.equal(run.child.pid, undefined);
    pid = Number(readFileSync(pidFile, "utf8"));
    for (let tries = 0; isRunning(pid) && tries < 200; tries += 1)
      await delay(25);
    assert.equal(isRunning(pid), false, "the command is still running");
  },
);

test(
  "owner loss before a command starts signals no process group",
  posixOnly,
  async (t) => {
    const kill = t.mock.method(process, "kill");
    // End the owner when the start request arrives, before it spawns.
    const run = startWithOwnerHook(
      `process.once("message", () => process.kill(process.pid, "SIGKILL"));`,
      "sleep",
      ["30"],
    );
    run.child.stdin.end();

    await assert.rejects(run.done, /Fixture process owner/);
    await assert.rejects(run.reap(), /Fixture process owner/);
    await assert.rejects(run.reap(), /Fixture process owner/);
    assert.equal(kill.mock.callCount(), 0);
  },
);
