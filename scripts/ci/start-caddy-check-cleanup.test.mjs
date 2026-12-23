// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the cleanup of the temporary replacement-check containers of
// `scripts/vps/start-caddy.sh` when a `docker rm --force` of one fails. The
// script runs against a stubbed `docker`. A failed check ends the script
// before the readiness wait, so these fixtures do not need /proc/uptime.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { pythonSkipReason } from "./fixture-python.mjs";

const startCaddy = fileURLToPath(
  new URL("../vps/start-caddy.sh", import.meta.url),
);
const image = `caddy:2.11.9@sha256:${"c".repeat(64)}`;
const oldImage = `caddy:2.10.0@sha256:${"a".repeat(64)}`;

function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  const bash = spawnSync(
    "bash",
    ["-c", "((BASH_VERSINFO[0] * 100 + BASH_VERSINFO[1] >= 404))"],
    { timeout: 5000 },
  );
  if (bash.status !== 0) return "start-caddy.sh needs Bash 4.4 or newer";
  const timeout = spawnSync("timeout", ["--signal=KILL", "5s", "true"], {
    timeout: 5000,
  });
  if (timeout.status !== 0) return "timeout with --signal is not available";
  // The validation path compares service routes with python3.
  return pythonSkipReason();
}

const skip = skipReason();

// Stub behavior:
//   STUB_HANG       the check (`adapt` or `validate`) that outlives its limit
//                   and leaves its named container.
//   STUB_FAIL       the check that fails after `--rm` removed its container.
//   STUB_RM_FAILS   the number of check-container removals that fail while the
//                   container stays.
const dockerStub = `#!/usr/bin/env bash
shift 2
printf '%s\\n' "$*" >> "$STUB_DIR/calls.log"
case "$1 $2" in
  "container ls") echo caddy-id ;;
  "container inspect") echo '${oldImage}|true|local' ;;
  "image inspect") ;;
  "run --rm")
    check=adapt
    if [[ "$*" == *" caddy validate "* ]]; then check=validate; fi
    if [[ "\${STUB_HANG:-}" == "$check" ]]; then
      # The daemon owns the container, so it outlives the killed client.
      echo "$4" > "$STUB_DIR/check-container"
      exec sleep 60
    fi
    if [[ "\${STUB_FAIL:-}" == "$check" ]]; then exit 1; fi
    if [[ "$check" == adapt ]]; then echo '{}'; fi
    ;;
  "exec caddy-id") printf '{}\\n200\\n"/config/ abcd"' ;;
  "rm --force")
    if [[ "$3" != caddy-check-* || ! -f "$STUB_DIR/check-container" ]]; then
      echo "Error response from daemon: No such container: $3" >&2
      exit 1
    fi
    failed="$(cat "$STUB_DIR/rm-failures" 2> /dev/null || echo 0)"
    if (( failed < \${STUB_RM_FAILS:-0} )); then
      echo $((failed + 1)) > "$STUB_DIR/rm-failures"
      echo "Error response from daemon: stub removal failed" >&2
      exit 1
    fi
    rm -f "$STUB_DIR/check-container"
    ;;
  *)
    echo "unexpected docker call: $*" >&2
    exit 2
    ;;
esac
`;

// Records each limit that the script requests and shortens its 25-second check
// limit for the hanging check only.
const timeoutOverride = `timeout() {
  printf '%s %s\\n' "$2" "\${*:6}" >> "$STUB_DIR/limits.log"
  if [[ -n "\${STUB_HANG:-}" && "$2" == 25s && "$*" == *" caddy $STUB_HANG "* ]]; then
    command timeout "$1" 1s "\${@:3}"
  else
    command timeout "$@"
  fi
}
`;

function run(t, env) {
  const dir = mkdtempSync(join(tmpdir(), "start-caddy-cleanup-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(bin, "docker"), dockerStub);
  chmodSync(join(bin, "docker"), 0o755);
  writeFileSync(join(dir, "timeout.bash"), timeoutOverride);
  const result = spawnSync("bash", [startCaddy, image, dir, "delino"], {
    encoding: "utf8",
    env: {
      ...process.env,
      ...env,
      BASH_ENV: join(dir, "timeout.bash"),
      PATH: `${bin}${delimiter}${process.env.PATH}`,
      STUB_DIR: dir,
    },
    timeout: 60_000,
    killSignal: "SIGKILL",
  });
  const lines = (name) =>
    readFileSync(join(dir, name), "utf8").trim().split("\n");
  const calls = lines("calls.log");
  return {
    ...result,
    calls,
    removals: calls.filter((call) => call.startsWith("rm ")),
    boundedRemovals: lines("limits.log").filter((line) =>
      /^25s rm --force /.test(line),
    ),
    checkContainerExists: existsSync(join(dir, "check-container")),
  };
}

// The checks fail before the script removes or recreates the proxy.
function assertProxyUntouched(result) {
  assert.deepEqual(
    result.calls.filter(
      (call) =>
        call.startsWith("run --detach") || /^rm .* caddy-id$/.test(call),
    ),
    [],
  );
}

const warnings = (stderr) =>
  stderr.match(/could not remove the temporary Caddy check container/g) ?? [];

function assertRemovals(result, check, count) {
  assert.equal(result.removals.length, count, result.stderr);
  assert.match(
    result.removals[0],
    new RegExp(`^rm --force caddy-check-${check}-[0-9]+$`),
  );
  // Each attempt targets the same name under the 25-second limit.
  assert.deepEqual(new Set(result.removals).size, 1);
  assert.equal(result.boundedRemovals.length, count);
}

const failures = [
  ["adapt", /could not adapt the provisioning Caddyfile/],
  ["validate", /replacement Caddy image cannot start/],
];

for (const [check, failure] of failures) {
  test(
    `start-caddy retries a failed removal of the timed-out ${check} container on exit`,
    { skip },
    (t) => {
      const result = run(t, { STUB_HANG: check, STUB_RM_FAILS: "1" });
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, failure);
      assertRemovals(result, check, 2);
      assert.equal(warnings(result.stderr).length, 1, result.stderr);
      assert.equal(result.checkContainerExists, false);
      assertProxyUntouched(result);
    },
  );

  test(
    `start-caddy reports a later failed removal of the ${check} container`,
    { skip },
    (t) => {
      const result = run(t, { STUB_HANG: check, STUB_RM_FAILS: "2" });
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, failure);
      assertRemovals(result, check, 2);
      assert.equal(warnings(result.stderr).length, 2, result.stderr);
      assert.equal(result.checkContainerExists, true);
      assertProxyUntouched(result);
    },
  );

  test(
    `start-caddy removes the ${check} container once when the removal succeeds or it is absent`,
    { skip },
    (t) => {
      for (const env of [{ STUB_HANG: check }, { STUB_FAIL: check }]) {
        const result = run(t, env);
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, failure);
        assertRemovals(result, check, 1);
        assert.equal(warnings(result.stderr).length, 0, result.stderr);
        assert.equal(result.checkContainerExists, false);
        assertProxyUntouched(result);
      }
    },
  );
}
