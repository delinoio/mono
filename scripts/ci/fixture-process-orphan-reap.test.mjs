// SPDX-License-Identifier: Apache-2.0
//
// Owner loss after the direct fixture command exited, while a descendant still
// runs in the owner's process group.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { startProcessGroup } from "./fixture-process.mjs";

const skip =
  process.platform === "win32"
    ? "the fixtures use POSIX process groups"
    : false;

// Signal zero also succeeds on a zombie. A Linux host can leave an orphan
// unreaped, so read its state there.
function alive(pid) {
  try {
    process.kill(pid, 0);
  } catch (error) {
    if (error?.code === "ESRCH") return false;
    throw error;
  }
  if (process.platform !== "linux") return true;
  try {
    return !/\) Z /.test(readFileSync(`/proc/${pid}/stat`, "utf8"));
  } catch {
    // The next poll sees the result of signal zero again.
    return true;
  }
}

async function waitFor(condition, what) {
  for (let attempt = 0; attempt < 200; attempt += 1) {
    if (condition()) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  assert.fail(`timed out waiting for ${what}`);
}

// The command leaves a same-group descendant, reports the owner and descendant
// PIDs, and exits. The descendant ends itself after a minute, far beyond every
// wait here, so a failed run cannot leave it behind.
function commandSource(descendantStdio) {
  return `
    const { spawn } = require("node:child_process");
    const descendant = spawn(
      process.execPath,
      ["-e", "setTimeout(() => {}, 60_000)"],
      { stdio: ${JSON.stringify(descendantStdio)} },
    );
    descendant.unref();
    process.stdout.write(process.ppid + " " + descendant.pid + "\\n");
  `;
}

for (const [name, descendantStdio] of [
  ["holds the captured output", "inherit"],
  ["closed the captured output", "ignore"],
]) {
  test(
    `owner loss after command exit stops a descendant that ${name}`,
    { skip, timeout: 30_000 },
    async (t) => {
      const { child, done, reap } = startProcessGroup(process.execPath, [
        "-e",
        commandSource(descendantStdio),
      ]);
      t.after(() => reap().catch(() => {}));

      let output = "";
      child.stdout.on("data", (chunk) => (output += chunk));
      await waitFor(
        () => output.includes("\n") && child.exitCode === 0,
        "the command to report its descendant and exit",
      );
      const [ownerPid, descendantPid] = output.trim().split(" ").map(Number);
      assert.ok(ownerPid > 1);
      assert.ok(descendantPid > 1);
      t.after(() => {
        // The descendant can exit between the liveness check and the signal,
        // because the owner teardown that this test provokes stops it.
        try {
          if (alive(descendantPid)) process.kill(descendantPid, "SIGKILL");
        } catch (error) {
          if (error?.code !== "ESRCH") throw error;
        }
      });
      // Without an inherited pipe the command result is complete here.
      if (descendantStdio === "ignore") assert.equal((await done).status, 0);
      assert.ok(alive(descendantPid));

      // Signal only the owner, never its group: the owner cannot run teardown.
      process.kill(ownerPid, "SIGKILL");

      if (descendantStdio === "inherit")
        await assert.rejects(done, /Fixture process owner disconnected/);
      await assert.rejects(reap(), /Fixture process owner disconnected/);
      await waitFor(() => !alive(descendantPid), "the descendant to exit");
    },
  );
}
