// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const module = fileURLToPath(
  new URL("./fixture-infisical-host.mjs", import.meta.url),
);
const unix = process.platform !== "win32";

// Imports the module in a child process whose PATH holds only the given stub
// commands, so the probe sees a controlled host.
function probe(t, stubs) {
  const dir = mkdtempSync(join(tmpdir(), "infisical-host-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  mkdirSync(bin);
  for (const [name, body] of Object.entries(stubs)) {
    const file = join(bin, name);
    writeFileSync(file, `#!/bin/sh\n${body}\n`);
    chmodSync(file, 0o755);
  }
  const result = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `import { infisicalHostPrerequisites as p } from ${JSON.stringify(module)}; console.log(JSON.stringify(p()));`,
    ],
    { encoding: "utf8", env: { PATH: bin } },
  );
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

const sh = 'exec /bin/sh "$@"';
const bash = (major, minor) => `echo "${major} ${minor}"`;

test("skips without throwing when sh is missing", { skip: !unix }, (t) => {
  assert.equal(probe(t, {}).skip, "sh is not available");
});

test("skips when jq is not installed", { skip: !unix }, (t) => {
  assert.equal(probe(t, { sh }).skip, "jq is not installed");
});

test("skips when Bash is older than 4.4", { skip: !unix }, (t) => {
  const stubs = { sh, jq: "exit 0", bash: bash(3, 2) };
  // `command -v` needs the stub to be found through PATH, which holds only bin.
  assert.equal(
    probe(t, stubs).skip,
    "the helper needs Bash 4.4 or newer, found 3.2",
  );
  assert.equal(
    probe(t, { ...stubs, bash: bash(4, 3) }).skip,
    "the helper needs Bash 4.4 or newer, found 4.3",
  );
});

test("accepts Bash 4.4 and newer", { skip: !unix }, (t) => {
  for (const version of [bash(4, 4), bash(5, 0)]) {
    assert.equal(probe(t, { sh, jq: "exit 0", bash: version }).skip, false);
  }
});
