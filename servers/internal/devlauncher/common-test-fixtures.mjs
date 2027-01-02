// SPDX-License-Identifier: FSL-1.1-ALv2
// Test-only fixtures of the development launcher tests of the servers. No
// launcher imports this module.
import { execFile, execFileSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";

// A directory with a fake `go`, removed after the test.
export function fakeGo(t, tmpPrefix, script) {
  const dir = mkdtempSync(join(tmpdir(), `${tmpPrefix}-fake-go-`));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, "go");
  writeFileSync(file, `#!/bin/sh\n${script}\n`);
  chmodSync(file, 0o755);
  return dir;
}

export const envRecord = (output) =>
  JSON.parse(output.split("\n").find((line) => line.includes('"event":"env"')));

// Removes the SGR sequences that the launchers wrap around JSON diagnostics,
// so tests that parse a record are independent of NO_COLOR and the terminal.
export const stripAnsi = (text) => text.replace(/\x1b\[[0-9;]*m/g, "");

export const descendantPid = (file) =>
  Number(readFileSync(file, "utf8").trim());

// The pids a fixture recorded. Anything that is not a plain process number is
// an unverified record and counts as no record.
export function recordedPids(pidsFile) {
  if (!existsSync(pidsFile)) return [];
  return readFileSync(pidsFile, "utf8")
    .split(/\s+/)
    .filter((entry) => /^\d+$/.test(entry))
    .map(Number)
    .filter((pid) => pid > 1);
}

// The one-shot synchronous inspection of a process that the launcher already
// ended. Bound it so that a stalled `ps` fails the test instead of hanging or
// reading as "nothing is running". Observations that must not block the test
// thread use `observeExit` below.
const PsTimeout = 10_000;

export function runningPids(
  pids,
  { env = process.env, timeout = PsTimeout } = {},
) {
  if (pids.length === 0) return [];
  try {
    const states = execFileSync(
      "ps",
      ["-o", "pid=,stat=", "-p", pids.join(",")],
      { encoding: "utf8", env, timeout, killSignal: "SIGKILL" },
    );
    return states
      .trim()
      .split("\n")
      .flatMap((line) => {
        const [pid, state] = line.trim().split(/\s+/);
        // An orphaned zombie has exited and holds no output pipe.
        return state && !state.startsWith("Z") ? [Number(pid)] : [];
      });
  } catch (error) {
    if (error.code === "ETIMEDOUT") {
      throw new Error(
        `ps -o pid=,stat= -p ${pids.join(",")} did not answer within ${timeout} ms`,
        { cause: error },
      );
    }
    if (error.status !== 1) throw error;
    return [];
  }
}

// A synchronous probe would stop the timers and the cleanup that must still
// run while a stalled `ps` holds the test thread. The inspection below is
// asynchronous: every call gets the time left in its observation budget (at most
// `PsTimeout`) and reports a stall or a failure as unverified processes, so
// that it can never satisfy an "all exited" assertion.
const ObservePollMs = 25;

// Inspects `pids` with one `ps` call. It reports the pids that are running and
// the pids whose state could not be verified. A zombie has exited and holds no
// output pipe, so it counts as gone. When `ps` does not answer within
// `timeoutMs`, the call settles at once and kills `ps`, even if a stub's child
// keeps the output pipe open.
export function inspectPids(
  pids,
  { env = process.env, timeoutMs = PsTimeout } = {},
) {
  if (pids.length === 0) {
    return Promise.resolve({ running: [], unverified: [] });
  }
  return new Promise((resolve) => {
    let settled = false;
    let timer;
    const settle = (result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(result);
    };
    const unverified = () => settle({ running: [], unverified: [...pids] });
    const child = execFile(
      "ps",
      ["-o", "pid=,stat=", "-p", pids.join(",")],
      { encoding: "utf8", env, killSignal: "SIGKILL" },
      (error, stdout) => {
        // `ps` exits with status 1 when none of the processes exists.
        if (error && !(error.code === 1 && stdout.trim() === "")) {
          unverified();
          return;
        }
        const running = stdout
          .trim()
          .split("\n")
          .flatMap((line) => {
            const [pid, state] = line.trim().split(/\s+/);
            return state && !state.startsWith("Z") ? [Number(pid)] : [];
          });
        settle({ running, unverified: [] });
      },
    );
    timer = setTimeout(
      () => {
        child.kill("SIGKILL");
        child.stdout?.destroy();
        unverified();
      },
      Math.max(1, timeoutMs),
    );
  });
}

// Observes `pids` until they all exited or `budgetMs` has passed, and reports
// what the last inspection found. No inspection starts after the deadline, and
// each one gets only the time that is left. When no inspection could finish,
// every pid is unverified. `probe`, `now` and `sleep` are replaceable for tests.
export async function observeExit(
  pids,
  {
    budgetMs,
    probe = inspectPids,
    now = () => performance.now(),
    sleep = delay,
  },
) {
  const deadline = now() + budgetMs;
  let state = { running: [], unverified: [...pids] };
  while (pids.length) {
    const remaining = deadline - now();
    if (remaining <= 0) break;
    state = await probe(pids, { timeoutMs: Math.min(remaining, PsTimeout) });
    if (state.running.length === 0 && state.unverified.length === 0) break;
    const left = deadline - now();
    if (left <= 0) break;
    await sleep(Math.min(ObservePollMs, left));
  }
  return pids.length ? state : { running: [], unverified: [] };
}
