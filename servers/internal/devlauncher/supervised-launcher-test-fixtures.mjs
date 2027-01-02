// SPDX-License-Identifier: FSL-1.1-ALv2
// Test-only fixtures of the sandcrew-api and sandrun-api launcher tests, whose
// launchers share `supervised-launcher.mjs`. No launcher imports this module.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import {
  existsSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import {
  inspectPids,
  observeExit,
  recordedPids,
  stripAnsi,
} from "./common-test-fixtures.mjs";

// Allow the POSIX supervisor's five-second grace period plus time for stdio.
export const CleanupTimeout = 10_000;

// macOS may spend several seconds checking a newly written executable on
// first launch. Until the stubs no longer need that check, do it before
// measuring ps and supervisor deadlines, without running the fixture body.
export function writeStub(file, script) {
  writeFileSync(
    file,
    `#!/bin/sh\n[ "$1" = --warm-fixture ] && exit 0\n${script}\n`,
    {
      mode: 0o755,
    },
  );
  if (process.platform === "darwin") {
    execFileSync(file, ["--warm-fixture"], { timeout: 30_000 });
  }
}

// Fixture teardown must never signal a PID taken from a file: the recorded
// process may have exited and its number may belong to an unrelated process by
// now. Fixture scripts instead poll a private stop marker (and carry a short
// self-exit deadline), so teardown creates the marker, observes with `probe`
// and reports what is still running without sending any signal.
export async function stopFixture({
  stopFile,
  pids,
  probe = inspectPids,
  timeout = 5_000,
}) {
  writeFileSync(stopFile, "");
  return observeExit(pids, { budgetMs: timeout, probe });
}

// Fake `go` scripts for the build drain tests. The build leaves a background
// subshell with ignored standard streams, so it holds none of the launcher's
// pipes, publishes its pid and ends without any signal to the launcher. The
// descendant polls a private stop marker and carries a finite self-exit
// deadline, so fixture teardown never has to signal a recorded PID. The
// `lingering` part publishes the pid first; the 37 build then exits.
const lingeringDescendant = [
  '(n=0; while [ ! -e "$FIXTURE_STOP" ] && [ "$n" -lt 30 ]; do sleep 1; n=$((n+1)); done) >/dev/null 2>&1 </dev/null &',
  'echo "$!" > "$PIDS_FILE"',
];
export const failingBuildScript = [...lingeringDescendant, "exit 37"].join(
  "\n",
);
// The built server records that it started and whether the descendant the
// build published was still running at that moment, so a launcher that skips
// the server or starts it before the drain fails the test. A zombie counts as
// ended because it has exited and holds no output pipe.
const startRecordSuffix = ".server";
const recordingServerScript = [
  "#!/bin/sh",
  'pid=$(cat "$PIDS_FILE")',
  'state=$(ps -o stat= -p "$pid" 2>/dev/null | tr -d " ")',
  'case "$state" in ""|Z*) alive=0 ;; *) alive=1 ;; esac',
  `echo "started alive=$alive" > "$PIDS_FILE${startRecordSuffix}"`,
  "exit 0",
].join("\n");
export const succeedingBuildScript = [
  'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
  `cat > "$out" <<'SERVER'\n${recordingServerScript}\nSERVER`,
  'chmod 755 "$out"',
  ...lingeringDescendant,
  "exit 0",
].join("\n");

// Teardown for the drain fixtures. It never signals a PID taken from a file:
// the recorded process may have exited and its number may belong to an
// unrelated process by now. It asks the descendant to leave through the stop
// marker, observes it and reports survivors as a diagnostic. A missing PID
// file or a failed observation must not skip removing the fixture files.
export async function stopDescendants({
  dir,
  file,
  stopFile,
  diagnostic,
  probe,
  timeout,
}) {
  try {
    const { running, unverified } = await stopFixture({
      stopFile,
      pids: recordedPids(file),
      probe,
      timeout,
    });
    if (running.length) {
      diagnostic(`fixture processes still running: ${running}`);
    }
    if (unverified.length) {
      diagnostic(`fixture processes not verified: ${unverified}`);
    }
  } catch (error) {
    diagnostic(`fixture teardown could not observe: ${error.message}`);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

// Returns why the record proves the server did not start with the build's
// descendant still running, or an empty string when it does.
export function serverStartRecordProblem(record) {
  if (record === undefined) return "the server never recorded its startup";
  const match = /^started alive=([01])\s*$/.exec(record);
  if (!match) return `the startup record is invalid: ${JSON.stringify(record)}`;
  return match[1] === "0"
    ? ""
    : "the server started while a build descendant was still running";
}

export const readServerStartRecord = (pidsFile) => {
  try {
    return readFileSync(`${pidsFile}${startRecordSuffix}`, "utf8");
  } catch (error) {
    if (error.code === "ENOENT") return undefined;
    throw error;
  }
};

// The fixtures that depend on the package under test. `launcher` is the path of
// its launcher script, `tmpPrefix` starts the names of the temporary
// directories and `eventPrefix` starts the names of the launcher's log events.
export function supervisedLauncherFixtures({
  launcher,
  tmpPrefix,
  eventPrefix,
}) {
  function start(t, env, buildTmp) {
    const child = spawn(process.execPath, [launcher], {
      env,
      stdio: ["ignore", "pipe", "pipe"],
      shell: false,
    });
    let output = "";
    let stderr = "";
    child.stdout.on("data", (d) => (output += d));
    child.stderr.on("data", (d) => {
      stderr += d;
      output += d;
    });
    const closed = once(child, "close").then(([code, signal]) => ({
      code,
      signal,
    }));
    t.after(async () => {
      let timer;
      try {
        if (child.pid && child.exitCode === null && child.signalCode === null) {
          // Killing the launcher closes the supervisor's private channel and
          // makes it stop the entire phase group on POSIX.
          child.kill("SIGKILL");
        }
        const deadline = new Promise((_, reject) => {
          timer = setTimeout(() => {
            const error = new Error(
              `launcher output did not close within ${CleanupTimeout}ms\n${output}`,
            );
            // Node reports the test timeout in preference to a teardown error.
            t.diagnostic(error.message);
            reject(error);
          }, CleanupTimeout);
        });
        await Promise.race([closed, deadline]);
      } finally {
        clearTimeout(timer);
        // Release our ends even if an inherited pipe missed the cleanup
        // deadline.
        child.stdout.destroy();
        child.stderr.destroy();
        child.unref();
        if (buildTmp) rmSync(buildTmp, { recursive: true, force: true });
      }
    });
    return { child, closed, output: () => output, stderr: () => stderr };
  }

  function descendantPidsFile(t) {
    const dir = mkdtempSync(join(tmpdir(), `${tmpPrefix}-drain-`));
    const file = join(dir, "pids");
    const stopFile = join(dir, "stop");
    // The drain under test ends the descendant; this only covers a failed test.
    t.after(() =>
      stopDescendants({
        dir,
        file,
        stopFile,
        diagnostic: (message) => t.diagnostic(message),
      }),
    );
    writeFileSync(file, "");
    return { file, stopFile };
  }

  // A `ps` shim for the group wait after a forced stop. Its first call (the
  // prerequisite check) and the rows of real processes come from the real `ps`.
  // Once the fake build has published its process group, every later listing
  // also reports one extra non-zombie member of that group (state `D`, as for a
  // process in uninterruptible sleep that SIGKILL has not ended yet) for the
  // first `liveListings` listings, or for all of them when it is null.
  function fakePsReportingLiveMember(t, { liveListings }) {
    const dir = mkdtempSync(join(tmpdir(), `${tmpPrefix}-live-ps-`));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
    const groupFile = join(dir, "group");
    const calls = join(dir, "called");
    const limit =
      liveListings === null ? "" : `&& [ "$n" -le ${liveListings} ]`;
    writeStub(
      join(dir, "ps"),
      [
        `if [ ! -e "${calls}" ]; then : > "${calls}"; exec ${realPs} "$@"; fi`,
        `${realPs} "$@"`,
        `if [ -s "${groupFile}" ]; then`,
        `  echo x >> "${calls}"; n=$(wc -l < "${calls}")`,
        `  if :${limit}; then echo "2147483646 $(cat "${groupFile}") D"; fi`,
        "fi",
        "",
      ].join("\n"),
    );
    return { psDir: dir, groupFile, realPs };
  }

  // A `ps` whose listings start to fail once `failFile` exists. The launcher's
  // prerequisite check runs before that, with the real `ps`.
  function fakePsFailingAfter(t) {
    const dir = mkdtempSync(join(tmpdir(), `${tmpPrefix}-failing-ps-`));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
    const failFile = join(dir, "fail");
    writeStub(
      join(dir, "ps"),
      `if [ -e "${failFile}" ]; then exit 1; fi\nexec ${realPs} "$@"\n`,
    );
    return { psDir: dir, failFile };
  }

  // No test can keep a real process group alive through SIGKILL, so this
  // preload replaces the coordinator's group SIGKILL: it either reports success
  // while the group stays in place or fails with EPERM. The supervisors keep the
  // real call.
  function groupKillFault(t, fault) {
    const dir = mkdtempSync(join(tmpdir(), `${tmpPrefix}-group-kill-`));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const preload = join(dir, "preload.mjs");
    const calls = join(dir, "calls");
    writeFileSync(
      preload,
      `import { appendFileSync } from "node:fs";
if (process.argv[2] === "--coordinate") {
  const kill = process.kill.bind(process);
  process.kill = (pid, signal) => {
    if (pid >= 0 || signal !== "SIGKILL") return kill(pid, signal);
    appendFileSync(${JSON.stringify(calls)}, "x");
    if (${JSON.stringify(fault)} === "denied") {
      throw Object.assign(new Error("kill EPERM"), { code: "EPERM" });
    }
    return true;
  };
}
`,
    );
    return {
      nodeOptions: [
        process.env.NODE_OPTIONS,
        `--import=${pathToFileURL(preload).href}`,
      ]
        .filter(Boolean)
        .join(" "),
      calls: () => (existsSync(calls) ? readFileSync(calls, "utf8").length : 0),
    };
  }

  const linesWith = (output, text) =>
    output.split("\n").filter((line) => line.includes(text));
  const failureRecords = (output) => linesWith(output, `${eventPrefix}_failed`);
  const liveGroupRecords = (output) =>
    linesWith(output, `${eventPrefix}_group_still_live`);
  const unconfirmedGroupRecords = (output) =>
    linesWith(output, `"event":"${eventPrefix}_group_exit_unconfirmed"`);

  function assertUnconfirmedStop({ output, tmp }, phase) {
    const records = unconfirmedGroupRecords(output);
    assert.equal(records.length, 1, output);
    const record = JSON.parse(stripAnsi(records[0]));
    assert.equal(record.phase, phase);
    assert.ok(record.processGroupId > 1, output);
    assert.deepEqual(readdirSync(tmp), [record.buildDir.split("/").pop()]);
  }

  return {
    start,
    descendantPidsFile,
    fakePsReportingLiveMember,
    fakePsFailingAfter,
    groupKillFault,
    failureRecords,
    liveGroupRecords,
    assertUnconfirmedStop,
  };
}
