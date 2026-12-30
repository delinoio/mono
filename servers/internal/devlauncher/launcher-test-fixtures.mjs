// SPDX-License-Identifier: FSL-1.1-ALv2
// Test-only build drain fixtures of the accounts-api and ownsand-api launcher
// tests, whose launchers share `launcher.mjs`. No launcher imports this module.
import { spawnSync } from "node:child_process";

export const DescendantSelfExitSeconds = 60;
export const DescendantStopTimeoutMs = 5_000;

// The built "server" records, as its first action, whether the build
// descendant is still running, and then exits. A zombie has ended, so it counts
// as gone. The record is the only evidence of the order of events: after the
// launcher exits, the descendant is gone in either order.
export const ServerStartRecord = Object.freeze({
  Ended: "descendant-ended",
  Alive: "descendant-alive",
});
export const serverStartRecordFile = (pidsFile) => `${pidsFile}.server-start`;
const recordingServerProgram = `#!/bin/sh
pid=$(cat "$PIDS_FILE")
state=$(ps -o stat= -p "$pid" 2>/dev/null)
case "$state" in
  ""|Z*) echo ${ServerStartRecord.Ended} > "$PIDS_FILE.server-start" ;;
  *) echo ${ServerStartRecord.Alive} > "$PIDS_FILE.server-start" ;;
esac
exit 0
`;

// Linux subreaper fixture. A zombie stays in its process group until its
// parent reaps it, and a subreaper that reaps late keeps it there. This
// wrapper makes itself a child subreaper, starts the launcher as its child,
// and reaps the fake build's descendant only after the fake server recorded
// that the descendant was still a zombie. It prints how long after the build
// published the descendant the fake server started. The launcher must not wait
// for the zombie: that time stays far below the five-second grace period.
// The launcher exits as soon as the fake server exits, and the wrapper polls
// only every 10 ms. A fake server that exited right after it started could end
// the launcher before the wrapper saw the start, and the wrapper then printed
// nothing. The fake server therefore stays alive until the wrapper has printed
// the measurement and reaped the descendant, and then it exits.
export const subreaperWrapper = `
import ctypes, os, signal, subprocess, sys, time
PR_SET_PDEATHSIG = 1
PR_SET_CHILD_SUBREAPER = 36
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != 0:
    sys.exit(97)
pids_file, started_file, released_file = sys.argv[1], sys.argv[2], sys.argv[3]
launcher = subprocess.Popen(
    sys.argv[4:],
    # The launcher must not outlive a wrapper that a test cleanup killed.
    preexec_fn=lambda: libc.prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0),
)
descendant = None
published = None
while launcher.poll() is None:
    now = time.monotonic()
    if descendant is None and os.path.exists(pids_file):
        text = open(pids_file).read().strip()
        if text.isdigit():
            descendant, published = int(text), now
    if descendant is not None and (
        os.path.exists(started_file) or now - published > 20
    ):
        print("server_started_after_ms=%d" % ((now - published) * 1000), flush=True)
        try:
            os.waitpid(descendant, 0)
        except ChildProcessError:
            pass
        open(released_file, "w").close()
        break
    time.sleep(0.01)
sys.exit(launcher.wait())
`;
const zombieRecordingServerProgram = `#!/bin/sh
pid=$(cat "$PIDS_FILE")
ps -o stat= -p "$pid" > "$PIDS_FILE.descendant-state" 2>/dev/null
echo started > "$PIDS_FILE.started"
# Stay alive until the wrapper released this server. The bound keeps a dead
# wrapper from leaving the server running: 1000 polls of 10 ms.
i=0
while [ ! -e "$PIDS_FILE.released" ] && [ "$i" -lt 1000 ]; do
  sleep 0.01
  i=$((i + 1))
done
exit 0
`;
export const hasPython = (() => {
  const probe = spawnSync("python3", ["-c", "import ctypes"], {
    stdio: "ignore",
  });
  return probe.status === 0;
})();
// The 5 s grace period must not elapse: the zombie is the only group member.
export const ZombieWaitBudgetMs = 4_000;

// Fake `go` scripts for the build drain tests. The build leaves a descendant
// in its own process group with ignored standard streams, so it holds none of
// the launcher's pipes, publishes its pid and ends without any signal to the
// launcher. `lingering` publishes the pid first; the 37 build then exits.
// `descendantLoop` is the shell loop of that descendant, which each test
// package defines with its own stop conditions.
export function drainBuildScripts(descendantLoop) {
  const lingeringDescendant = [
    `(${descendantLoop}) >/dev/null 2>&1 </dev/null &`,
    'echo "$!" > "$PIDS_FILE"',
  ];
  const buildServer = (program) => [
    'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
    `cat > "$out" <<'PROGRAM'\n${program}PROGRAM`,
    'chmod 755 "$out"',
    ...lingeringDescendant,
    "exit 0",
  ];
  return {
    failingBuildScript: [...lingeringDescendant, "exit 37"].join("\n"),
    succeedingBuildScript: buildServer(recordingServerProgram).join("\n"),
    zombieRecordingBuildScript: buildServer(zombieRecordingServerProgram).join(
      "\n",
    ),
  };
}

// Registers the teardown of a fixture that records the build descendant, and
// returns the fixture.
export function descendantPidsFile(t, fixture) {
  t.after(async () => {
    const survivors = await fixture.teardown();
    if (survivors.length) {
      t.diagnostic(`fixture processes still running: ${survivors}`);
    }
  });
  return fixture;
}
