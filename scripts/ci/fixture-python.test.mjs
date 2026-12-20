// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { pythonSkipReason } from "./fixture-python.mjs";

// The fake interpreters are POSIX shell scripts.
const skip =
  process.platform === "win32" && "fake interpreters are shell scripts";

function fakePython(t, body) {
  const dir = mkdtempSync(join(tmpdir(), "fixture-python-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const path = join(dir, "python3");
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
  return path;
}

test("skips with the required version for Python 3.8", { skip }, (t) => {
  // Python 3.8 prints its version, then fails on `"".removesuffix`.
  const reason = pythonSkipReason(fakePython(t, "echo 3.8; exit 1"));
  assert.match(reason, /Python 3\.9 or newer/);
  assert.match(reason, /found 3\.8/);
});

test("does not skip for a supported interpreter", { skip }, (t) => {
  assert.equal(pythonSkipReason(fakePython(t, "echo 3.12; exit 0")), false);
});

test("keeps the missing interpreter message", () => {
  assert.equal(
    pythonSkipReason("python3-that-does-not-exist"),
    "python3-that-does-not-exist is not installed",
  );
});

test(
  "skips with a readable reason when the interpreter stalls",
  { skip },
  (t) => {
    // `exec` replaces the shell, so killing the process also ends the sleep.
    const started = Date.now();
    const reason = pythonSkipReason(fakePython(t, "exec sleep 30"), {
      probeTimeoutMs: 200,
    });
    assert.match(reason, /python3 did not answer within 0\.2s$/);
    assert.ok(
      Date.now() - started < 10_000,
      "the stalled probe must return near its deadline",
    );
  },
);
